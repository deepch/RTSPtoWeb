package server

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/push"
)

// The RTMP push API (refactor stage 9), next to the channel API and in its
// envelope. A target is addressed by its index in the channel's "push"
// list. Changes are saved to config.json; they restart only the pushers
// that changed, not the camera. Stream keys are masked in every answer
// (mask_push.go).

// pushRoutes registers the push API.
func (s *Server) pushRoutes() {
	const base = "/stream/{uuid}/channel/{channel}/push"
	s.api("GET "+base, s.pushList)
	s.api("POST "+base+"/add", s.pushAdd)
	s.api("POST "+base+"/{index}/edit", s.pushEdit)
	s.api("GET "+base+"/{index}/delete", s.pushDelete)
	s.api("POST "+base+"/{index}/delete", s.pushDelete)
	s.api("DELETE "+base+"/{index}/delete", s.pushDelete)
}

// errPushNotFound is a 404 with its own text.
var errPushNotFound = notFoundError("push target not found")

type notFoundError string

func (e notFoundError) Error() string        { return string(e) }
func (e notFoundError) Is(target error) bool { return target == errNotFound }

// pushTargetJSON is one target as GET .../push lists it.
type pushTargetJSON struct {
	Index int    `json:"index"`
	URL   string `json:"url"`
	// Audio is the configured mode, "auto" when unset.
	Audio  string      `json:"audio"`
	Status push.Status `json:"status"`
}

// pushList is GET /stream/{uuid}/channel/{channel}/push: the targets in
// config order with their state.
func (s *Server) pushList(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	ch, err := s.storedChannel(id, n)
	if err != nil {
		fail(w, r, err)
		return
	}
	var running []push.Target
	if s.opts.Push != nil {
		running = s.opts.Push.Targets(id, n)
	}
	out := make([]pushTargetJSON, len(ch.Push))
	for i, p := range ch.Push {
		st := push.Status{State: push.StateConnecting}
		if i < len(running) && running[i].Config == p {
			st = running[i].Status
		}
		// The sample scrubs keys of 4 characters and more; a whole URL
		// echoed by a server is masked here as well.
		st.Error = strings.ReplaceAll(st.Error, p.URL, maskPushURL(p.URL))
		audio := p.Audio
		if audio == "" {
			audio = config.AudioAuto
		}
		out[i] = pushTargetJSON{Index: i, URL: maskPushURL(p.URL), Audio: audio, Status: st}
	}
	ok(w, out)
}

// pushAdd is POST /stream/{uuid}/channel/{channel}/push/add with
// {"url": "rtmp://...", "audio": "auto"}: the target is appended.
func (s *Server) pushAdd(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	var p config.Push
	if err := decode(w, r, &p); err != nil {
		fail(w, r, err)
		return
	}
	s.change(w, r, func() error {
		ch, err := s.storedChannel(id, n)
		if err != nil {
			return err
		}
		if _, err := keepPushURL(p.URL, nil, -1); err != nil {
			return badRequest{err}
		}
		return s.setPush(id, n, ch, append(slices.Clone(ch.Push), p))
	})
}

// pushEdit is POST /stream/{uuid}/channel/{channel}/push/{index}/edit. A
// URL sent back as the API gave it (key ***) keeps the stored key.
func (s *Server) pushEdit(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	var p config.Push
	if err := decode(w, r, &p); err != nil {
		fail(w, r, err)
		return
	}
	s.change(w, r, func() error {
		ch, i, err := s.storedTarget(id, n, r.PathValue("index"))
		if err != nil {
			return err
		}
		url, err := keepPushURL(p.URL, []string{ch.Push[i].URL}, 0)
		if err != nil {
			return badRequest{err}
		}
		p.URL = url
		targets := slices.Clone(ch.Push)
		targets[i] = p
		return s.setPush(id, n, ch, targets)
	})
}

// pushDelete is GET, POST or DELETE
// /stream/{uuid}/channel/{channel}/push/{index}/delete.
func (s *Server) pushDelete(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	s.change(w, r, func() error {
		ch, i, err := s.storedTarget(id, n, r.PathValue("index"))
		if err != nil {
			return err
		}
		return s.setPush(id, n, ch, slices.Delete(slices.Clone(ch.Push), i, i+1))
	})
}

// storedChannel is a channel as configured.
func (s *Server) storedChannel(id, n string) (config.Channel, error) {
	st, found := s.reg.Stream(id)
	if !found {
		return config.Channel{}, errStreamNotFound
	}
	ch, found := st.Channels[n]
	if !found {
		return config.Channel{}, errStreamNotFound
	}
	return ch, nil
}

// storedTarget is a channel and the index of one of its targets.
func (s *Server) storedTarget(id, n, index string) (config.Channel, int, error) {
	ch, err := s.storedChannel(id, n)
	if err != nil {
		return ch, 0, err
	}
	i, err := strconv.Atoi(index)
	if err != nil || i < 0 || i >= len(ch.Push) {
		return ch, 0, errPushNotFound
	}
	return ch, i, nil
}

// setPush checks the channel with its new targets as config.Normalize does
// and hands the targets to the registry.
func (s *Server) setPush(id, n string, ch config.Channel, targets []config.Push) error {
	ch.Push = targets
	if err := s.checkChannel(id, n, ch); err != nil {
		return err
	}
	if len(targets) == 0 {
		targets = nil
	}
	return s.reg.SetPush(id, n, targets)
}
