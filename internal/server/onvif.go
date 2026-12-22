package server

// ONVIF routes of stage 10 (plan 0.2 and 1.4), over internal/onvif:
//
//	POST /onvif/discover                               cameras found by WS-Discovery
//	POST /onvif/profiles                               profiles and stream URIs of one camera
//	GET  /stream/{uuid}/channel/{channel}/poster.jpg   JPEG still of the channel's camera
//
// The first two are management routes (Basic Auth, JSON body); poster.jpg
// is a video route behind the token backend with proto "poster". The
// password of a channel's onvif section is masked in API answers and kept
// on edit by the rules of mask.go.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/onvif"
)

// ProtoPoster is the proto sent to the token backend for poster.jpg.
const ProtoPoster = "poster"

// maxPosters is how many poster downloads run at once; more get 429.
const maxPosters = 4

// ONVIFOptions configure the ONVIF routes. Zero values take the defaults
// of internal/onvif.
type ONVIFOptions struct {
	// Discover finds cameras; nil uses onvif.Discoverer{}.Discover.
	Discover func(context.Context) ([]onvif.Camera, error)
	// Camera bounds the calls to one camera: timeout, answer size and,
	// in tests, the transport.
	Camera onvif.Options
}

var (
	errONVIFNotConfigured = errors.New("onvif is not configured for the channel")
	errDiscoverBusy       = errors.New("discovery is already running")
	errPostersBusy        = errors.New("too many poster requests")
)

// onvifState limits discovery to one at a time and posters to maxPosters.
type onvifState struct {
	discover sync.Mutex
	posters  chan struct{}
}

func (s *Server) onvifRoutes() {
	s.api("POST /stream/{uuid}/channel/{channel}/ptz", s.controlCamera)
	s.onvif.posters = make(chan struct{}, maxPosters)
	s.api("POST /onvif/discover", s.onvifDiscover)
	s.api("POST /onvif/profiles", s.onvifProfiles)
	s.video("GET /stream/{uuid}/channel/{channel}/poster.jpg", ProtoPoster, s.poster)
	s.video("GET /stream/{uuid}/channel/{channel}/snapshot.jpg", ProtoPoster, s.snapshot)
}

// onvifDiscover is POST /onvif/discover: the cameras on the LAN. The body
// is ignored; it takes up to 20 s.
func (s *Server) onvifDiscover(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if cs := s.opts.Config.Server; cs.HTTPLogin == "" || cs.HTTPPassword == "" || http.NewCrossOriginProtection().Check(r) != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	// Consume the small request before waiting. On HTTP/1 the server can
	// then observe a disconnected client and cancel the outstanding probe.
	if _, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, 4096)); err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	if !s.onvif.discover.TryLock() {
		failWith(w, r, http.StatusTooManyRequests, errDiscoverBusy)
		return
	}
	defer s.onvif.discover.Unlock()
	discover := s.opts.ONVIF.Discover
	if discover == nil {
		discover = onvif.Discoverer{}.Discover
	}
	cameras, err := discover(r.Context())
	if r.Context().Err() != nil {
		return
	}
	if err != nil {
		slog.Warn("onvif: discovery failed")
		failWith(w, r, http.StatusBadGateway, errors.New("discovery failed"))
		return
	}
	// Annotate results without returning channel URLs or opening sources.
	type result struct {
		onvif.Camera
		Added bool `json:"added,omitempty"`
	}
	hosts := map[string]bool{}
	for _, stream := range s.reg.Streams() {
		for _, ch := range stream.Channels {
			if ch.ONVIF != nil {
				if endpoint, err := onvif.DeviceEndpoint(ch.ONVIF.Host); err == nil {
					u, _ := url.Parse(endpoint)
					hosts[u.Hostname()] = true
				}
			}
			if u, err := url.Parse(ch.URL); err == nil && u.Hostname() != "" {
				hosts[u.Hostname()] = true
			}
		}
	}
	out := make([]result, 0, len(cameras))
	for _, cam := range cameras {
		out = append(out, result{cam, hosts[cam.Address]})
	}
	ok(w, out)
}

// profilesRequest is the body of POST /onvif/profiles. With stream and
// channel, a password that is *** or empty stands for the one stored in
// that channel's onvif section, when host and user are the same.
type profilesRequest struct {
	Host     string `json:"host"`
	User     string `json:"user"`
	Password string `json:"password"`
	Stream   string `json:"stream,omitempty"`
	Channel  string `json:"channel,omitempty"`
}

// profileJSON is one profile in the answer. The stream URI has no user
// information and its password parameters are masked: the client adds
// the credentials to the channel URL itself.
type profileJSON struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	URI   string `json:"uri,omitempty"`
}

// onvifProfiles is POST /onvif/profiles: the media profiles of one camera
// with their RTSP stream URIs, to fill a channel URL.
func (s *Server) onvifProfiles(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var req profilesRequest
	if err := decode(w, r, &req); err != nil {
		fail(w, r, err)
		return
	}
	cfg := &config.ONVIF{Host: req.Host, User: req.User, Password: req.Password}
	if req.Stream != "" || req.Channel != "" {
		var stored *config.ONVIF
		if st, found := s.reg.Stream(req.Stream); found {
			if ch, found := st.Channels[req.Channel]; found {
				stored = ch.ONVIF
			}
		}
		kept, err := keepONVIFPassword(cfg, stored)
		if err != nil {
			fail(w, r, badRequest{err})
			return
		}
		cfg = kept
	} else if cfg.Password == maskedPassword {
		fail(w, r, badRequest{errPasswordRequired})
		return
	}
	if _, err := onvif.DeviceEndpoint(cfg.Host); err != nil {
		fail(w, r, badRequest{err})
		return
	}
	profiles, err := onvif.Profiles(r.Context(), credentials(cfg), s.opts.ONVIF.Camera)
	if err != nil {
		s.cameraFailed(w, r, err)
		return
	}
	out := make([]profileJSON, 0, len(profiles))
	for _, p := range profiles {
		out = append(out, profileJSON{Token: p.Token, Name: p.Name, URI: withoutUserinfo(p.URI)})
	}
	ok(w, out)
}

// poster is GET /stream/{uuid}/channel/{channel}/poster.jpg: a JPEG from
// the snapshot URI of the channel's ONVIF camera, fetched on each request.
func (s *Server) poster(w http.ResponseWriter, r *http.Request) {
	st, found := s.reg.Stream(r.PathValue("uuid"))
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	ch, found := st.Channels[r.PathValue("channel")]
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	if ch.ONVIF == nil {
		failWith(w, r, http.StatusNotFound, errONVIFNotConfigured)
		return
	}
	select {
	case s.onvif.posters <- struct{}{}:
		defer func() { <-s.onvif.posters }()
	default:
		failWith(w, r, http.StatusTooManyRequests, errPostersBusy)
		return
	}
	image, err := onvif.Poster(r.Context(), credentials(ch.ONVIF), s.opts.ONVIF.Camera)
	if err != nil {
		s.cameraFailed(w, r, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "image/jpeg")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.Write(image)
}

// cameraFailed answers a failed camera call: 400 for a bad host, 502 with
// a fixed text otherwise. The error goes to the log; it holds no password.
func (s *Server) cameraFailed(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, onvif.ErrBadHost) {
		fail(w, r, badRequest{onvif.ErrBadHost})
		return
	}
	slog.Info("onvif: camera request failed", "path", r.URL.Path, "err", onvif.Describe(err))
	failWith(w, r, http.StatusBadGateway, errors.New(onvif.Describe(err)))
}

// failWith answers status 0 with err and the given code.
func failWith(w http.ResponseWriter, r *http.Request, code int, err error) {
	slog.Debug("http: request refused", "method", r.Method, "path", r.URL.Path, "code", code, "err", err)
	writeJSON(w, code, message{Status: 0, Payload: err.Error()})
}

func credentials(c *config.ONVIF) onvif.Credentials {
	return onvif.Credentials{Host: c.Host, User: c.User, Password: c.Password}
}

// withoutUserinfo drops user and password from a stream URI and masks
// password query parameters.
func withoutUserinfo(u string) string {
	prefix, _, _, rest, _, _ := splitURL(u)
	return maskURL(joinURL(prefix, "", "", rest, false, false))
}

// onvifJSON is a channel's onvif section in API answers, password masked.
type onvifJSON struct {
	Host     string `json:"host"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

func onvifOut(c *config.ONVIF) *onvifJSON {
	if c == nil {
		return nil
	}
	out := &onvifJSON{Host: c.Host, User: c.User}
	if c.Password != "" {
		out.Password = maskedPassword
	}
	return out
}

// keepONVIFPassword returns the onvif section to store when a client sends
// sent for a channel that had old. As for camera URLs (keepPassword), a
// password that is *** or empty stands for the stored one when host and
// user are the same; *** for another host or user, or with nothing
// stored, is refused, so a stored password never goes to a host the
// client chose. A new password is taken as sent.
func keepONVIFPassword(sent, old *config.ONVIF) (*config.ONVIF, error) {
	if sent == nil {
		return nil, nil
	}
	out := *sent
	if out.Password != "" && out.Password != maskedPassword {
		return &out, nil
	}
	if old != nil && old.Password != "" {
		if onvif.SameHost(out.Host, old.Host) && out.User == old.User {
			out.Password = old.Password
			return &out, nil
		}
		if out.Password == maskedPassword {
			return nil, errPasswordRequired
		}
	}
	if out.Password == maskedPassword {
		return nil, errPasswordRequired
	}
	return &out, nil
}

// keepONVIF applies keepONVIFPassword to a channel being replaced.
func keepONVIF(ch *config.Channel, old config.Channel) error {
	kept, err := keepONVIFPassword(ch.ONVIF, old.ONVIF)
	if err != nil {
		return err
	}
	ch.ONVIF = kept
	return nil
}
