package server

import (
	"net/http"
	"runtime"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	if cs := s.opts.Config.Server; cs.HTTPLogin == "" || cs.HTTPPassword == "" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	type row struct {
		Stream  string   `json:"stream"`
		Channel string   `json:"channel"`
		Name    string   `json:"name"`
		State   string   `json:"state"`
		Viewers int      `json:"viewers"`
		Codecs  []string `json:"codecs"`
		streams.Metrics
	}
	rows := []row{}
	var total int64
	viewers := 0
	for id, stream := range s.reg.Streams() {
		for key := range stream.Channels {
			ch, err := s.reg.Channel(id, key)
			if err != nil {
				continue
			}
			st := ch.Status()
			m := ch.Metrics()
			total += m.Bits
			viewers += st.Viewers
			state := "idle"
			switch {
			case m.Age != nil && *m.Age > 5000:
				state = "stalled"
			case len(st.Codecs) > 0:
				state = "online"
			case st.LastError != "":
				state = "unavailable"
			case st.Running:
				state = "connecting"
			}
			rows = append(rows, row{id, key, stream.Name, state, st.Viewers, st.Codecs, m})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, message{1, map[string]any{"uptime_s": int64(time.Since(s.started).Seconds()), "goroutines": runtime.NumGoroutine(), "bps": total, "viewers": viewers, "channels": rows}})
}
