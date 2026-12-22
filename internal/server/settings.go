package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"strings"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// The same narrow allowlist drives reads and writes. Access, secrets, file
// paths and network destinations stay under the control of the operator.
func settingsFields(c *config.Server) map[string]any {
	return map[string]any{
		"log_level":            &c.LogLevel,
		"save_max_duration":    &c.SaveMaxDuration,
		"save_max_per_channel": &c.SaveMaxPerChannel,
		"save_max_total":       &c.SaveMaxTotal,
		"webrtc_port":          &c.WebRTCPort,
		"webrtc_port_min":      &c.WebRTCPortMin,
		"webrtc_port_max":      &c.WebRTCPortMax,
	}
}

func (s *Server) serverSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	active := s.opts.Config.Server
	writable := active.HTTPLogin != "" && active.HTTPPassword != "" && s.opts.ConfigPath != ""
	var patch map[string]json.RawMessage
	if r.Method == http.MethodPost {
		scheme := "http://"
		if r.TLS != nil {
			scheme = "https://"
		}
		site := r.Header.Get("Sec-Fetch-Site")
		if !writable || r.Header.Get("Origin") != scheme+r.Host || (site != "" && site != "same-origin") || r.Header.Get("X-RTSPtoWeb-Settings") != "1" {
			http.Error(w, "Authenticated same-origin request required.", 403)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil || json.Unmarshal(data, &patch) != nil || len(patch) == 0 {
			http.Error(w, "Invalid settings request.", 400)
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := active
	if s.pending != nil {
		next = *s.pending
	}
	fields := settingsFields(&next)
	if patch != nil {
		for k, v := range patch {
			dst, ok := fields[k]
			if !ok || string(v) == "null" || json.Unmarshal(v, dst) != nil {
				http.Error(w, "Unknown setting or invalid value.", 400)
				return
			}
		}
		check := config.Config{Server: next}
		if err := check.Normalize(); err != nil {
			http.Error(w, "Check the log level, recording limits and WebRTC ports.", 400)
			return
		}
		if err := saveSettings(s.opts.ConfigPath, patch); err != nil {
			http.Error(w, "Cannot replace the configuration file. Check permissions and directory mounts.", 500)
			return
		}
		s.pending = &next
	}
	writeJSON(w, 200, map[string]any{"settings": fields, "writable": writable, "restart": !reflect.DeepEqual(fields, settingsFields(&active))})
}

// Patch the original document so even unrecognized extensions survive.
// Reject ambiguous section names instead of creating a second server section.
func saveSettings(path string, patch map[string]json.RawMessage) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if err = json.Unmarshal(data, &doc); err != nil {
		return err
	}
	var server map[string]json.RawMessage
	if json.Unmarshal(doc["server"], &server) != nil || server == nil {
		return errors.New("invalid server section")
	}
	for key := range doc {
		if key != "server" && strings.EqualFold(key, "server") {
			return errors.New("ambiguous server section")
		}
	}
	for k, v := range patch {
		for key := range server {
			if strings.EqualFold(key, k) {
				delete(server, key)
			}
		}
		server[k] = v
	}
	doc["server"], err = json.Marshal(server)
	if err != nil {
		return err
	}
	data, err = json.Marshal(doc)
	if err != nil {
		return err
	}
	if _, _, err = config.Parse(data); err != nil {
		return err
	}
	return config.SaveAtomic(path, doc)
}
