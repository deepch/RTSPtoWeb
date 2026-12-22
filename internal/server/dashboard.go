package server

import (
	"github.com/deepch/RTSPtoWeb/internal/streams"
	"net/http"
	"runtime"
	"time"
)

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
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
	for id, stream := range s.reg.Streams() {
		for key := range stream.Channels {
			ch, err := s.reg.Channel(id, key)
			if err != nil {
				continue
			}
			st := ch.Status()
			state := "idle"
			switch {
			case len(st.Codecs) > 0:
				state = "online"
			case st.LastError != "":
				state = "unavailable"
			case st.Running:
				state = "connecting"
			}
			rows = append(rows, row{id, key, stream.Name, state, st.Viewers, st.Codecs, ch.Metrics()})
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, message{1, map[string]any{"uptime_s": int64(time.Since(s.started).Seconds()), "goroutines": runtime.NumGoroutine(), "channels": rows}})
}
