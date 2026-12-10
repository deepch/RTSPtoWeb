// Package httpapi is the RTSPtoWeb HTTP server on top of the catalog.
//
// Paths are the ones the old process served. Management JSON is status and
// payload. Basic auth is on the API only when both http_login and
// http_password are set. http_auth puts the demo pages, including the four
// player pages, under that same check. HLS, HLS-LL, MSE, WebRTC, and
// save/mp4 stay without basic auth. token.enable asks RemoteAuthorization
// before those streams.
//
// The process does not listen on rtsp_port and does not import internal/rtsp.
package httpapi

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"sync"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/catalog"
	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av"
)

const idleFor = 20 * time.Second

// Server is the HTTP API and the demo pages.
type Server struct {
	cat  *catalog.Catalog
	web  string
	tmpl *template.Template

	// openFn, when set, replaces the catalog relay. Tests use it.
	openFn func(context.Context, string, string) (server.Source, func(), error)
	// gather overrides WebRTC ICE gathering. Zero keeps the library default.
	// Negative returns the answer without waiting.
	gather time.Duration
	// idle, when set, replaces the 20s cutter timeout. Tests use a short one.
	idle time.Duration

	root   context.Context
	cancel context.CancelFunc

	mu    sync.Mutex
	gates map[string]*gate
	live  map[string]*running
}

type gate struct {
	done chan struct{}
	run  *running
	err  error
}

type running struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	hls    *server.HLSLL
	ts     *tsLive
	mp     *fmp4Live
	timer  *time.Timer
	noted  bool
}

// New builds the server. webDir is the demo tree (templates and static).
// Pages are parsed when the directory is there. http_demo false still
// constructs; the page routes answer 404 until a catalog reload turns it on
// only if the templates were parsed at New.
func New(cat *catalog.Catalog, webDir string) (*Server, error) {
	if cat == nil {
		return nil, errors.New("httpapi: nil catalog")
	}
	root, cancel := context.WithCancel(context.Background())
	s := &Server{
		cat:    cat,
		web:    webDir,
		root:   root,
		cancel: cancel,
		gates:  map[string]*gate{},
		live:   map[string]*running{},
	}
	pattern := filepath.Join(webDir, "templates", "*.tmpl")
	tmpl, err := template.ParseGlob(pattern)
	if err != nil {
		if cat.Config().Server.HTTPDemo {
			cancel()
			return nil, err
		}
	} else {
		s.tmpl = tmpl
	}
	return s, nil
}

// Close stops viewers started by this server. It does not close the catalog.
func (s *Server) Close() {
	s.cancel()
	s.mu.Lock()
	live := s.live
	s.live = map[string]*running{}
	s.mu.Unlock()
	for _, r := range live {
		r.stopTimer()
		r.cancel()
	}
}

// ServeHTTP is the public router.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, accept, origin, Cache-Control, X-Requested-With")
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS, GET, PUT, DELETE")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.routes().ServeHTTP(w, r)
}

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.page("index.tmpl", "index"))
	mux.HandleFunc("GET /pages/stream/list", s.page("stream_list.tmpl", "stream_list"))
	mux.HandleFunc("GET /pages/stream/add", s.page("add_stream.tmpl", "add_stream"))
	mux.HandleFunc("GET /pages/stream/edit/{uuid}", s.page("edit_stream.tmpl", "edit_stream"))
	mux.HandleFunc("GET /pages/player/hls/{uuid}/{channel}", s.page("play_hls.tmpl", "play_hls"))
	mux.HandleFunc("GET /pages/player/mse/{uuid}/{channel}", s.page("play_mse.tmpl", "play_mse"))
	mux.HandleFunc("GET /pages/player/webrtc/{uuid}/{channel}", s.page("play_webrtc.tmpl", "play_webrtc"))
	mux.HandleFunc("GET /pages/player/all/{uuid}/{channel}", s.page("play_all.tmpl", "play_all"))
	mux.HandleFunc("GET /pages/multiview", s.page("multiview.tmpl", "multiview"))
	mux.HandleFunc("/pages/multiview/full", s.fullPage)
	mux.HandleFunc("GET /pages/documentation", s.page("documentation.tmpl", "documentation"))
	mux.Handle("GET /static/", s.static())

	mux.HandleFunc("GET /streams", s.guardAPI(s.streams))
	mux.HandleFunc("POST /stream/{uuid}/add", s.guardAPI(s.streamAdd))
	mux.HandleFunc("POST /stream/{uuid}/edit", s.guardAPI(s.streamEdit))
	mux.HandleFunc("GET /stream/{uuid}/delete", s.guardAPI(s.streamDelete))
	mux.HandleFunc("GET /stream/{uuid}/reload", s.guardAPI(s.streamReload))
	mux.HandleFunc("GET /stream/{uuid}/info", s.guardAPI(s.streamInfo))
	mux.HandleFunc("POST /streams/multi/control/add", s.guardAPI(s.multiAdd))
	mux.HandleFunc("POST /streams/multi/control/delete", s.guardAPI(s.multiDelete))
	mux.HandleFunc("POST /stream/{uuid}/channel/{channel}/add", s.guardAPI(s.channelAdd))
	mux.HandleFunc("POST /stream/{uuid}/channel/{channel}/edit", s.guardAPI(s.channelEdit))
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/delete", s.guardAPI(s.channelDelete))
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/codec", s.guardAPI(s.channelCodec))
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/reload", s.guardAPI(s.channelReload))
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/info", s.guardAPI(s.channelInfo))

	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/hls/live/master.m3u8", s.hlsMaster)
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/hls/live/index.m3u8", s.hlsPlaylist)
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/hls/live/init.mp4", s.hlsInit)
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/hls/live/segment/{seq}/file.ts", s.hlsSegment)
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/hls/live/segment/{seq}/file.m4s", s.hlsFMP4Segment)
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/hlsll/live/{rest...}", s.hlsll)
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/mse", s.mse)
	mux.HandleFunc("POST /stream/{uuid}/channel/{channel}/webrtc", s.webrtc)
	mux.HandleFunc("GET /stream/{uuid}/channel/{channel}/save/mp4/fragment/{duration}", s.saveMP4)
	return mux
}

func (s *Server) static() http.Handler {
	files := http.StripPrefix("/static/", http.FileServer(http.Dir(filepath.Join(s.web, "static"))))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.cat.Config().Server.HTTPDemo {
			http.NotFound(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

type pageView struct {
	Port    string
	Streams map[string]config.Stream
	Version string
	Page    string
	UUID    string
	Channel string
	Options multiOptions
	Query   url.Values
}

// multiOptions is the JSON body of /pages/multiview/full.
// Player is a map keyed by cell index, as the old page accepted it.
type multiOptions struct {
	Grid   int                    `json:"grid"`
	Player map[string]multiPlayer `json:"player"`
}

type multiPlayer struct {
	UUID       string `json:"uuid"`
	Channel    int    `json:"channel"`
	PlayerType string `json:"playerType"`
}

func (s *Server) page(file, name string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.servePage(w, r) {
			return
		}
		view := s.view(name, r)
		s.render(w, file, view)
	}
}

func (s *Server) fullPage(w http.ResponseWriter, r *http.Request) {
	if !s.servePage(w, r) {
		return
	}
	var options multiOptions
	if r.Method == http.MethodPost && r.Body != nil {
		_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&options)
	}
	view := s.view("fullscreenmulti", r)
	view.Options = options
	s.render(w, "fullscreenmulti.tmpl", view)
}

func (s *Server) servePage(w http.ResponseWriter, r *http.Request) bool {
	if !s.cat.Config().Server.HTTPDemo || s.tmpl == nil {
		http.NotFound(w, r)
		return false
	}
	return s.allowPage(w, r)
}

func (s *Server) view(name string, r *http.Request) pageView {
	cfg := s.cat.Config()
	streams := cfg.Streams
	if streams == nil {
		streams = map[string]config.Stream{}
	}
	return pageView{
		Port:    cfg.Server.HTTPPort,
		Streams: streams,
		Version: time.Now().UTC().Format(time.RFC3339),
		Page:    name,
		UUID:    r.PathValue("uuid"),
		Channel: r.PathValue("channel"),
		Query:   r.URL.Query(),
	}
}

func (s *Server) render(w http.ResponseWriter, file string, view pageView) {
	// The templates use the lowercase keys the old gin.H maps used.
	data := map[string]any{
		"port":    view.Port,
		"streams": view.Streams,
		"version": view.Version,
		"page":    view.Page,
		"uuid":    view.UUID,
		"channel": view.Channel,
		"options": view.Options,
		"query":   view.Query,
	}
	var buf bytes.Buffer
	if err := s.tmpl.ExecuteTemplate(&buf, file, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) guardAPI(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.allowAPI(w, r) {
			return
		}
		next(w, r)
	}
}

// allowAPI requires basic auth only when both login and password are set.
func (s *Server) allowAPI(w http.ResponseWriter, r *http.Request) bool {
	user, pass, on := s.basic()
	if !on {
		return true
	}
	return s.checkBasic(w, r, user, pass)
}

// allowPage requires that same basic auth only when http_auth is also set.
func (s *Server) allowPage(w http.ResponseWriter, r *http.Request) bool {
	srv := s.cat.Config().Server
	user, pass, on := s.basic()
	if !on || !srv.HTTPAuth {
		return true
	}
	return s.checkBasic(w, r, user, pass)
}

func (s *Server) basic() (user, pass string, on bool) {
	srv := s.cat.Config().Server
	if srv.HTTPLogin == "" || srv.HTTPPassword == "" {
		return "", "", false
	}
	return srv.HTTPLogin, srv.HTTPPassword, true
}

func (s *Server) checkBasic(w http.ResponseWriter, r *http.Request, user, pass string) bool {
	gotUser, gotPass, ok := r.BasicAuth()
	if !ok || subtle.ConstantTimeCompare([]byte(gotUser), []byte(user)) != 1 || subtle.ConstantTimeCompare([]byte(gotPass), []byte(pass)) != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="RTSPtoWeb"`)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

type message struct {
	Status  int `json:"status"`
	Payload any `json:"payload"`
}

func writeJSON(w http.ResponseWriter, code, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "    ")
	_ = enc.Encode(message{Status: status, Payload: payload})
}

func readJSON(w http.ResponseWriter, r *http.Request, dest any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	return dec.Decode(dest)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// codecsPassed returns the source codecs unchanged.
// H265 is not removed here. WebRTC skips it later, inside the library,
// when the offer has no H265 rtpmap.
func codecsPassed(src server.Source) ([]av.CodecData, error) {
	if src == nil {
		return nil, errors.New("nil source")
	}
	codecs, err := src.Codecs()
	if err != nil {
		return nil, err
	}
	return append([]av.CodecData(nil), codecs...), nil
}
