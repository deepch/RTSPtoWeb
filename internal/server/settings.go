package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// The same narrow allowlist drives reads and writes. Access and file paths
// stay under operator control. The TURN password is handled separately.
func settingsFields(c *config.Server) map[string]any {
	return map[string]any{
		"ice_servers":          &c.ICEServers,
		"ice_username":         &c.ICEUsername,
		"ice_candidates":       &c.ICECandidates,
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
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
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
	// JSON decoding reuses slice capacity. Isolate active and pending state.
	next.ICEServers = slices.Clone(next.ICEServers)
	next.ICECandidates = slices.Clone(next.ICECandidates)
	fields := settingsFields(&next)
	if patch != nil {
		for k, v := range patch {
			if k == "ice_credential" || k == "clear_ice_credential" {
				continue
			}
			dst, ok := fields[k]
			if !ok || string(v) == "null" || json.Unmarshal(v, dst) != nil {
				http.Error(w, "Unknown setting or invalid value.", 400)
				return
			}
		}
		if err := updateICE(&next, patch); err != nil {
			http.Error(w, err.Error(), 400)
			return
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
	restart := next.ICECredential != active.ICECredential || !reflect.DeepEqual(fields, settingsFields(&active))
	// Do not echo malformed legacy URLs containing inline credentials.
	for _, raw := range next.ICEServers {
		if !validICEURL(raw) {
			delete(fields, "ice_servers")
		}
	}
	for _, ip := range next.ICECandidates {
		if !validCandidate(ip) {
			delete(fields, "ice_candidates")
		}
	}
	if !writable {
		delete(fields, "ice_username")
		delete(fields, "ice_servers")
		delete(fields, "ice_candidates")
	}
	result := map[string]any{"settings": fields, "writable": writable, "restart": restart}
	if writable {
		result["credential_set"] = next.ICECredential != ""
	}
	writeJSON(w, 200, result)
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
