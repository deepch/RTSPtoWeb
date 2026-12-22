package server

import (
	"github.com/deepch/RTSPtoWeb/internal/onvif"
	"net/http"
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
	if err := decode(w, r, &cmd); err != nil || !cmd.Valid() {
		w.WriteHeader(400)
		return
	}
	result, err := onvif.Control(r.Context(), credentials(cfg), s.opts.ONVIF.Camera, cmd)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	writeJSON(w, 200, message{1, result})
}
