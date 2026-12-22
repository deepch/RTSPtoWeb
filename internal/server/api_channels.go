package server

import (
	"context"
	"errors"
	"net/http"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// channelInfo is GET /stream/{uuid}/channel/{channel}/info.
func (s *Server) channelInfo(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	st, found := s.reg.Stream(id)
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	ch, found := st.Channels[n]
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	ok(w, s.channelOut(id, n, ch, true))
}

// channelCodec is GET /stream/{uuid}/channel/{channel}/codec: the codecs of
// the source, as vdk CodecData, like master. It starts an on-demand source
// and waits for it up to CodecTimeout; then 503 (master: 500).
func (s *Server) channelCodec(w http.ResponseWriter, r *http.Request) {
	c, err := s.reg.Channel(r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		fail(w, r, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.opts.CodecTimeout)
	defer cancel()
	codecs, err := c.Codecs(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			err = errCodecNotReady
		}
		fail(w, r, err)
		return
	}
	ok(w, codecs)
}

// channelAdd is POST /stream/{uuid}/channel/{channel}/add.
func (s *Server) channelAdd(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	var ch config.Channel
	if err := decode(w, r, &ch); err != nil {
		fail(w, r, err)
		return
	}
	s.change(w, r, func() error {
		if _, found := s.reg.Stream(id); !found {
			return errStreamNotFound
		}
		if err := s.checkChannel(id, n, ch); err != nil {
			return err
		}
		return s.reg.AddChannel(id, n, ch)
	})
}

// channelEdit is POST /stream/{uuid}/channel/{channel}/edit: the channel is
// replaced and restarts, the others keep running. A URL with the masked
// password keeps the stored one, and so do push targets with the masked
// stream key (api_push.go).
func (s *Server) channelEdit(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	var ch config.Channel
	if err := decode(w, r, &ch); err != nil {
		fail(w, r, err)
		return
	}
	s.change(w, r, func() error {
		st, found := s.reg.Stream(id)
		if !found {
			return errStreamNotFound
		}
		old, found := st.Channels[n]
		if !found {
			return errStreamNotFound
		}
		if err := keepONVIF(&ch, old); err != nil {
			return badRequest{err}
		}
		url, err := keepPassword(ch.URL, old.URL)
		if err != nil {
			return badRequest{err}
		}
		ch.URL = url
		if ch.Push, err = keepPushes(ch.Push, old.Push); err != nil {
			return badRequest{err}
		}
		if err := s.checkChannel(id, n, ch); err != nil {
			return err
		}
		return s.reg.EditChannel(id, n, ch)
	})
}

// channelDelete is GET, POST or DELETE /stream/{uuid}/channel/{channel}/delete.
func (s *Server) channelDelete(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	s.change(w, r, func() error { return s.reg.DeleteChannel(id, n) })
}

// channelReload is GET /stream/{uuid}/channel/{channel}/reload: the channel
// reconnects, config.json does not change.
func (s *Server) channelReload(w http.ResponseWriter, r *http.Request) {
	id, n := r.PathValue("uuid"), r.PathValue("channel")
	s.mu.Lock()
	defer s.mu.Unlock()
	st, found := s.reg.Stream(id)
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	ch, found := st.Channels[n]
	if !found {
		fail(w, r, errStreamNotFound)
		return
	}
	if err := s.reg.EditChannel(id, n, ch); err != nil {
		fail(w, r, err)
		return
	}
	ok(w, success)
}

// checkChannel validates a channel as config.Normalize does at load time.
func (s *Server) checkChannel(streamID, id string, ch config.Channel) error {
	if err := s.opts.Config.CheckChannel(streamID, id, ch); err != nil {
		return badRequest{err}
	}
	return nil
}
