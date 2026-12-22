package server

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/deepch/RTSPtoWeb/internal/onvif"
)

func (s *Server) controlCamera(w http.ResponseWriter, r *http.Request) {
	cs := s.opts.Config.Server
	if cs.HTTPLogin == "" || cs.HTTPPassword == "" || r.Header.Get("X-PTZ") != "1" || http.NewCrossOriginProtection().Check(r) != nil {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	st, ok := s.reg.Stream(r.PathValue("uuid"))
	cfg := st.Channels[r.PathValue("channel")].ONVIF
	if !ok || cfg == nil {
		fail(w, r, errNotFound)
		return
	}
	var cmd onvif.Command
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&cmd) != nil || decoder.Decode(new(any)) != io.EOF || !cmd.Valid() {
		w.WriteHeader(400)
		return
	}
	// Keep Stop available even while camera discovery or moves are busy.
	if cmd.Action != "stop" {
		select {
		case s.onvif.posters <- struct{}{}:
			defer func() { <-s.onvif.posters }()
		default:
			w.WriteHeader(429)
			return
		}
	}
	result, err := onvif.Control(r.Context(), credentials(cfg), s.opts.ONVIF.Camera, cmd)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	writeJSON(w, 200, message{1, result})
}
