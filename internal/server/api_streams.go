package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// streamJSON and channelJSON are a stream and a channel as the master API
// shows them: the keys of config.json and "status" (1 while the source is
// online), passwords masked. The info routes add viewers, bitrate and
// last_error (plan 1.4).
type streamJSON struct {
	Name     string                 `json:"name,omitempty"`
	Channels map[string]channelJSON `json:"channels,omitempty"`
}

type channelJSON struct {
	RetrySeconds          int  `json:"retry_seconds,omitempty"`
	PacketTimeoutSeconds  int  `json:"packet_timeout_seconds,omitempty"`
	RTSPKeepAliveSeconds  int  `json:"rtsp_keep_alive_seconds,omitempty"`
	WebRTCKeyframeSeconds int  `json:"webrtc_keyframe_seconds,omitempty"`
	RTSPDescribeWildcard  bool `json:"rtsp_describe_wildcard,omitempty"`
	RTSPSetupSeconds      int  `json:"rtsp_setup_seconds,omitempty"`

	Name               string `json:"name,omitempty"`
	URL                string `json:"url,omitempty"`
	OnDemand           bool   `json:"on_demand,omitempty"`
	Debug              bool   `json:"debug,omitempty"`
	Status             int    `json:"status,omitempty"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify,omitempty"`
	Audio              bool   `json:"audio,omitempty"`
	UDP                bool   `json:"udp,omitempty"`
	MaxViewers         int    `json:"max_viewers,omitempty"`
	// Push is the RTMP push targets, stream keys masked (api_push.go).
	Push []config.Push `json:"push,omitempty"`

	// ONVIF is the camera's onvif section, password masked (stage 10).
	ONVIF *onvifJSON `json:"onvif,omitempty"`

	*channelInfo
}

// channelInfo is only in the answers of the info routes.
type channelInfo struct {
	Viewers   int    `json:"viewers"`
	Bitrate   int64  `json:"bitrate"`
	LastError string `json:"last_error,omitempty"`
}

// channelOut builds the answer for one channel. cfg is the channel as
// configured, without channel_defaults, as the client sent it.
func (s *Server) channelOut(streamID, id string, cfg config.Channel, info bool) channelJSON {
	out := channelJSON{
		RetrySeconds:          cfg.RetrySeconds,
		PacketTimeoutSeconds:  cfg.PacketTimeoutSeconds,
		RTSPKeepAliveSeconds:  cfg.RTSPKeepAliveSeconds,
		WebRTCKeyframeSeconds: cfg.WebRTCKeyframeSeconds,
		RTSPDescribeWildcard:  cfg.RTSPDescribeWildcard,
		RTSPSetupSeconds:      cfg.RTSPSetupSeconds,

		Name:               cfg.Name,
		URL:                maskURL(cfg.URL),
		OnDemand:           cfg.OnDemand,
		Debug:              cfg.Debug,
		InsecureSkipVerify: cfg.InsecureTLS,
		Audio:              !cfg.DisableAudio,
		UDP:                cfg.UDP,
		MaxViewers:         cfg.MaxViewers,
		Push:               maskPushes(cfg.Push),
	}
	out.ONVIF = onvifOut(cfg.ONVIF)
	c, err := s.reg.Channel(streamID, id)
	if err != nil {
		return out
	}
	st := c.Status()
	// Status is computed from relay: the source is connected and its
	// codecs are known, as master set status 1 after the codecs.
	if st.Running && len(st.Codecs) > 0 {
		out.Status = 1
	}
	if info {
		out.channelInfo = &channelInfo{Viewers: st.Viewers, Bitrate: st.Bitrate, LastError: st.LastError}
	}
	return out
}

func (s *Server) streamOut(id string, cfg config.Stream, info bool) streamJSON {
	out := streamJSON{Name: cfg.Name}
	if len(cfg.Channels) > 0 {
		out.Channels = make(map[string]channelJSON, len(cfg.Channels))
		for n, ch := range cfg.Channels {
			out.Channels[n] = s.channelOut(id, n, ch, info)
		}
	}
	return out
}

// streamsList is GET /streams.
func (s *Server) streamsList(w http.ResponseWriter, r *http.Request) {
	all := s.reg.Streams()
	out := make(map[string]streamJSON, len(all))
	for id, st := range all {
		out[id] = s.streamOut(id, st, false)
	}
	ok(w, out)
}

// streamInfo is GET /stream/{uuid}/info.
func (s *Server) streamInfo(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uuid")
	st, found := s.reg.Stream(id)
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	ok(w, s.streamOut(id, st, true))
}

// streamAdd is POST /stream/{uuid}/add.
func (s *Server) streamAdd(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uuid")
	var st config.Stream
	if err := decode(w, r, &st); err != nil {
		fail(w, r, err)
		return
	}
	s.change(w, r, func() error {
		if err := s.check(id, st); err != nil {
			return err
		}
		return s.reg.AddStream(id, st)
	})
}

// streamEdit is POST /stream/{uuid}/edit. As in master it replaces the
// stream as a whole: channels left out of the body are removed. A channel
// URL with the masked password keeps the stored one.
func (s *Server) streamEdit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uuid")
	var st config.Stream
	if err := decode(w, r, &st); err != nil {
		fail(w, r, err)
		return
	}
	s.change(w, r, func() error {
		old, found := s.reg.Stream(id)
		if !found {
			return errStreamNotFound
		}
		for n, ch := range st.Channels {
			if o, ok := old.Channels[n]; ok {
				if err := keepONVIF(&ch, o); err != nil {
					return badRequest{fmt.Errorf("channel %q: %w", n, err)}
				}
				url, err := keepPassword(ch.URL, o.URL)
				if err != nil {
					return badRequest{fmt.Errorf("channel %q: %w", n, err)}
				}
				ch.URL = url
				if ch.Push, err = keepPushes(ch.Push, o.Push); err != nil {
					return badRequest{fmt.Errorf("channel %q: %w", n, err)}
				}
				st.Channels[n] = ch
			}
		}
		if err := s.check(id, st); err != nil {
			return err
		}
		return s.reg.EditStream(id, st)
	})
}

// streamDelete is GET, POST or DELETE /stream/{uuid}/delete.
func (s *Server) streamDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uuid")
	s.change(w, r, func() error { return s.reg.DeleteStream(id) })
}

// streamReload is GET /stream/{uuid}/reload: every channel reconnects. It
// changes nothing in config.json.
func (s *Server) streamReload(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("uuid")
	s.mu.Lock()
	defer s.mu.Unlock()
	st, found := s.reg.Stream(id)
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	if err := s.reg.EditStream(id, st); err != nil {
		fail(w, r, err)
		return
	}
	ok(w, success)
}

// multiAddRequest is the body of POST /streams/multi/control/add, the
// shape of config.json.
type multiAddRequest struct {
	Streams map[string]config.Stream `json:"streams"`
}

// streamsMultiAdd adds several streams. As in master the answer is 200 with
// a status per stream, and status 0 overall when one of them failed.
func (s *Server) streamsMultiAdd(w http.ResponseWriter, r *http.Request) {
	var req multiAddRequest
	if err := decode(w, r, &req); err != nil {
		fail(w, r, err)
		return
	}
	if len(req.Streams) == 0 {
		fail(w, r, badRequest{errStreamsLen0})
		return
	}
	s.multi(w, r, keys(req.Streams), func(id string) error {
		st := req.Streams[id]
		if err := s.check(id, st); err != nil {
			return err
		}
		return s.reg.AddStream(id, st)
	})
}

// streamsMultiDelete deletes the streams listed in the body.
func (s *Server) streamsMultiDelete(w http.ResponseWriter, r *http.Request) {
	var ids []string
	if err := decode(w, r, &ids); err != nil {
		fail(w, r, err)
		return
	}
	if len(ids) == 0 {
		fail(w, r, badRequest{errStreamsLen0})
		return
	}
	s.multi(w, r, ids, s.reg.DeleteStream)
}

// multi runs op for every id and saves once.
func (s *Server) multi(w http.ResponseWriter, r *http.Request, ids []string, op func(string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	resp := make(map[string]message, len(ids))
	status, changed := 1, false
	for _, id := range ids {
		if err := op(id); err != nil {
			code, text := errorOf(err)
			if code >= http.StatusInternalServerError {
				slog.Error("http: request failed", "method", r.Method, "path", r.URL.Path, "stream", id, "err", err)
			}
			resp[id] = message{Status: 0, Payload: text}
			status = 0
			continue
		}
		resp[id] = message{Status: 1, Payload: success}
		changed = true
	}
	if changed {
		if err := s.save(); err != nil {
			fail(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, message{Status: status, Payload: resp})
}

// change runs op and saves config.json, one change at a time.
func (s *Server) change(w http.ResponseWriter, r *http.Request, op func() error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := op(); err != nil {
		fail(w, r, err)
		return
	}
	if err := s.save(); err != nil {
		fail(w, r, err)
		return
	}
	ok(w, success)
}

// save writes the server settings, channel_defaults and the streams of the
// registry to the -config file.
func (s *Server) save() error {
	if s.opts.ConfigPath == "" {
		return nil
	}
	cfg := *s.opts.Config
	if s.pending != nil {
		cfg.Server = *s.pending
	}
	cfg.Streams = s.reg.Streams()
	return config.Save(s.opts.ConfigPath, &cfg)
}

// check validates a stream as config.Normalize does at load time.
func (s *Server) check(id string, st config.Stream) error {
	if err := s.opts.Config.CheckStream(id, st); err != nil {
		return badRequest{err}
	}
	return nil
}

// maxBody limits a request body; a config of many streams fits easily.
const maxBody = 1 << 20

// decode reads a JSON body as gin's BindJSON did; an error is a 400, a body
// over maxBody a 413.
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return err
		}
		return badRequest{err}
	}
	return nil
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
