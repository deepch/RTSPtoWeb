// Package server is the HTTP side of RTSPtoWeb: the management API of
// streams and channels, its authorization and CORS. The players (WebRTC,
// MSE, HLS, MP4) and the UI pages are added by the next stages.
//
// server.go is taken from RTSPtoWebRTC internal/server/server.go
// (github.com/deepch/RTSPtoWebRTC 46e6452): the net/http ServeMux with
// method patterns, ServeHTTP that answers CORS and OPTIONS before routing,
// cross_origin_domains, writeJSON. The adaptation: routes and answers of the
// RTSPtoWeb master API (envelope {status, payload}, see respond.go), the
// registry of internal/streams instead of one relay.Hub, Basic Auth and the
// token backend of master (middleware.go).
package server

import (
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/push"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// Options configure the server.
type Options struct {
	// Config holds the server settings and channel_defaults. Its Streams
	// are not used: the registry has them. The server does not change it.
	Config *config.Config
	// ConfigPath is the file -config named; every change made through the
	// API is saved there (issue #398). Empty does not save.
	ConfigPath string
	// CodecTimeout is how long the codec request waits for the source,
	// 5s by default as in master.
	CodecTimeout time.Duration
	// TokenTimeout limits the call to the token backend, 1s by default as
	// in master.
	TokenTimeout time.Duration
	// WebRTC configures the WebRTC players (webrtc.go).
	WebRTC WebRTCOptions
	// SaveDir is where save/mp4 writes, "save" by default as in master.
	SaveDir string
	// BeforeMP4Trailer, when set, is called by a save/mp4 recording just
	// before it writes the MP4 index. Tests use it to hold a recording.
	BeforeMP4Trailer func()
	// ONVIF configures discovery, profiles and posters (onvif.go).
	ONVIF ONVIFOptions
	// HLS configures HLS and LL-HLS (hls.go).
	HLS HLSOptions
	// Push reports the state of the RTMP push targets (api_push.go); nil
	// lists them as connecting.
	Push *push.Manager
}

// Server serves HTTP. Create it with New.
type Server struct {
	started time.Time
	reg     *streams.Registry
	opts    Options
	mux     *http.ServeMux
	handler http.Handler
	token   *http.Client
	sec     security // trusted proxies and the token cache (middleware.go)
	clients clientSessions
	viewers viewerCount // WebRTC and MSE viewers per channel, for max_viewers
	hls     hlsState

	// mu orders the changes and their saves, so config.json always holds
	// the last change.
	mu      sync.Mutex
	pending *config.Server // persisted settings for the next start, guarded by mu

	rec recordings // of save/mp4

	whep  sync.Map // opaque session ID to *whepSession
	onvif onvifState
}

// New builds the handler over the registry.
func New(reg *streams.Registry, opts Options) *Server {
	if opts.Config == nil {
		opts.Config = &config.Config{}
	}
	if opts.CodecTimeout <= 0 {
		opts.CodecTimeout = 5 * time.Second
	}
	if opts.TokenTimeout <= 0 {
		opts.TokenTimeout = time.Second
	}
	if opts.SaveDir == "" {
		opts.SaveDir = "save"
	}
	s := &Server{
		started: time.Now(), reg: reg,
		opts:  opts,
		mux:   http.NewServeMux(),
		token: &http.Client{Timeout: opts.TokenTimeout},
		sec:   newSecurity(opts.Config.Server),
	}
	if srv := opts.Config.Server; (srv.HTTPLogin == "") != (srv.HTTPPassword == "") {
		slog.Warn("only one of http_login and http_password is set: Basic Auth is off, the API is open")
	}
	s.routes()
	if s.opts.Config.Server.HTTPDemo {
		s.uiRoutes()
	}

	// Order: recover, log, CORS and OPTIONS, then the routes with their
	// authorization. A preflight carries no credentials, so OPTIONS is
	// answered before Basic Auth, as in master.
	s.handler = recoverPanics(logRequests(http.HandlerFunc(s.cors)))
	return s
}

// routes registers the management API of master. Every route is behind
// Basic Auth when http_login and http_password are set.
func (s *Server) routes() {
	s.whepRoutes()
	s.api("GET /server/settings", s.serverSettings)
	s.api("POST /server/settings", s.serverSettings)
	s.api("GET /clients", s.listClients)
	s.api("DELETE /client/delete/{id}", s.sameSite(s.endClient))
	s.api("GET /streams", s.streamsList)
	s.api("POST /streams/multi/control/add", s.streamsMultiAdd)
	s.api("POST /streams/multi/control/delete", s.streamsMultiDelete)

	s.api("GET /dashboard", s.dashboard)
	s.api("POST /stream/{uuid}/add", s.streamAdd)
	s.api("POST /stream/{uuid}/edit", s.streamEdit)
	// GET as in master; POST and DELETE as well (plan 1.4). The GET
	// delete and reload routes refuse a cross-site browser (csrf.go).
	s.api("GET /stream/{uuid}/delete", s.sameSite(s.streamDelete))
	s.api("POST /stream/{uuid}/delete", s.streamDelete)
	s.api("DELETE /stream/{uuid}/delete", s.streamDelete)
	s.api("GET /stream/{uuid}/reload", s.sameSite(s.streamReload))
	s.api("GET /stream/{uuid}/info", s.streamInfo)

	s.api("POST /stream/{uuid}/channel/{channel}/add", s.channelAdd)
	s.api("POST /stream/{uuid}/channel/{channel}/edit", s.channelEdit)
	s.api("GET /stream/{uuid}/channel/{channel}/delete", s.sameSite(s.channelDelete))
	s.api("POST /stream/{uuid}/channel/{channel}/delete", s.channelDelete)
	s.api("DELETE /stream/{uuid}/channel/{channel}/delete", s.channelDelete)
	s.api("GET /stream/{uuid}/channel/{channel}/codec", s.channelCodec)
	s.api("GET /stream/{uuid}/channel/{channel}/reload", s.sameSite(s.channelReload))
	s.api("GET /stream/{uuid}/channel/{channel}/info", s.channelInfo)

	// Browsers hide the HTTP status of a failed WebSocket or native media request.
	for kind, proto := range map[string]string{"mse": ProtoMSE, "hls": ProtoHLS, "hlsll": ProtoHLS, "webrtc": ProtoWebRTC} {
		s.video("HEAD /stream/{uuid}/channel/{channel}/access/"+kind, proto, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusNoContent)
		})
	}
	s.video("POST /stream/{uuid}/channel/{channel}/webrtc", ProtoWebRTC, s.streamWebRTC)
	s.video("GET /stream/{uuid}/channel/{channel}/save/mp4/fragment/{duration}", ProtoSave, s.saveMP4)
	s.hlsRoutes()
	s.onvifRoutes()
	s.mseRoutes()
	s.pushRoutes()

	// Anything else is an error in the envelope as well.
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fail(w, r, errNotFound)
	})
}

// Wait refuses new save/mp4 recordings and waits for the running ones.
// They end by themselves once the registry stops its channels.
func (s *Server) Wait() { s.rec.wait() }

// ServeHTTP handles a request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

// cors applies CORS and routes the request (RTSPtoWebRTC ServeHTTP). The
// methods and headers are those master allowed, plus x-access-token of the
// sample.
func (s *Server) cors(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	origins := s.opts.Config.Server.CrossOriginDomains
	if origin := r.Header.Get("Origin"); len(origins) == 0 || slices.Contains(origins, "*") {
		// Any origin, never with credentials: a page on any site must not
		// call the API with the viewer's Basic Auth.
		h.Set("Access-Control-Allow-Origin", "*")
	} else if origin != "" && slices.Contains(origins, origin) {
		// Credentials only for an explicitly listed origin (PR #242).
		h.Set("Access-Control-Allow-Origin", origin)
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Add("Vary", "Origin")
	}
	h.Set("Access-Control-Allow-Headers", "Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, accept, origin, Cache-Control, X-Requested-With, x-access-token")
	h.Set("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, DELETE")
	if strings.HasSuffix(r.URL.Path, "/whep") || strings.Contains(r.URL.Path, "/whep/") {
		h.Set("Access-Control-Allow-Methods", "HEAD, POST, OPTIONS, PATCH, DELETE")
		h.Add("Access-Control-Allow-Headers", "If-Match")
		h.Set("Access-Control-Expose-Headers", "Location, Link, Accept-Patch, ETag")
		h.Set("Accept-Patch", trickle)
		h.Set("Cache-Control", "no-store")
	}
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.mux.ServeHTTP(w, r)
}

// api registers a management route: Basic Auth when it is configured, and
// a POST must say Content-Type: application/json. A form on another site
// cannot send that without a CORS preflight, so it cannot change streams
// with the viewer's credentials.
func (s *Server) api(pattern string, h http.HandlerFunc) {
	s.mux.Handle(pattern, s.basicAuth(requireJSON(h)))
}

// requireJSON answers 415 to a POST without a JSON Content-Type.
func requireJSON(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "application/json" {
				fail(w, r, errNotJSON)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}

// page registers a UI page (stage 6): Basic Auth only with http_auth.
func (s *Server) page(pattern string, h http.HandlerFunc) {
	if s.opts.Config.Server.HTTPAuth {
		s.mux.Handle(pattern, s.basicAuth(h))
		return
	}
	s.mux.Handle(pattern, h)
}

// static registers files that are always open, like /static in master.
func (s *Server) static(pattern string, h http.Handler) {
	s.mux.Handle(pattern, h)
}

// video registers a player route (stages 4a-4d): open, but asks the token
// backend when it is enabled. proto is what master sent: HLS, WS, WebRTC
// or save.
func (s *Server) video(pattern, proto string, h http.HandlerFunc) {
	s.mux.Handle(pattern, s.tokenAuth(proto, h))
}
