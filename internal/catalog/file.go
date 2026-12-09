package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// writeConfig replaces the file with a document config.Parse accepts.
// Keys the reader does not store (http_dir, http_debug, unknown keys) are
// not written back: they are not in config.Config.
func (c *Catalog) writeConfig(cfg config.Config) error {
	data, err := marshalConfig(cfg)
	if err != nil {
		return err
	}
	if _, warnings, err := config.Parse(data); err != nil {
		return fmt.Errorf("catalog: encode: %w", err)
	} else if len(warnings) != 0 {
		return fmt.Errorf("catalog: encode: %s", warnings[0])
	}
	return atomicWrite(c.path, data)
}

func marshalConfig(cfg config.Config) ([]byte, error) {
	srv, err := serverValue(cfg.Server)
	if err != nil {
		return nil, err
	}
	root := map[string]any{
		"server":  srv,
		"streams": streamsValue(cfg.Streams, cfg.ChannelDefaults),
	}
	if defaults := channelValue(cfg.ChannelDefaults, config.Channel{}); len(defaults) > 0 {
		root["channel_defaults"] = defaults
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return nil, fmt.Errorf("catalog: encode: %w", err)
	}
	return buf.Bytes(), nil
}

func serverValue(s config.Server) (map[string]any, error) {
	level, err := levelName(s.LogLevel)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"debug":               s.Debug,
		"log_level":           level,
		"http_auth":           s.HTTPAuth,
		"http_login":          s.HTTPLogin,
		"http_password":       s.HTTPPassword,
		"http_demo":           s.HTTPDemo,
		"http_port":           s.HTTPPort,
		"https":               s.HTTPS,
		"https_port":          s.HTTPSPort,
		"https_cert":          s.HTTPSCert,
		"https_key":           s.HTTPSKey,
		"https_auto_tls":      s.HTTPSAutoTLS,
		"https_auto_tls_name": s.HTTPSAutoTLSName,
		"rtsp_port":           s.RTSPPort,
		"ice_username":        s.ICEUsername,
		"ice_credential":      s.ICECredential,
		"token": map[string]any{
			"enable":  s.Token.Enable,
			"backend": s.Token.Backend,
		},
	}
	if s.ICEServers != nil {
		out["ice_servers"] = s.ICEServers
	}
	if s.ICECandidates != nil {
		out["ice_candidates"] = s.ICECandidates
	}
	if s.WebRTCPort != nil {
		out["webrtc_port"] = *s.WebRTCPort
	}
	if s.WebRTCPortMin != nil {
		out["webrtc_port_min"] = *s.WebRTCPortMin
	}
	if s.WebRTCPortMax != nil {
		out["webrtc_port_max"] = *s.WebRTCPortMax
	}
	return out, nil
}

func levelName(level slog.Level) (string, error) {
	switch level {
	case config.LevelTrace:
		return "trace", nil
	case slog.LevelDebug:
		return "debug", nil
	case slog.LevelInfo:
		return "info", nil
	case slog.LevelWarn:
		return "warn", nil
	case slog.LevelError:
		return "error", nil
	case config.LevelFatal:
		return "fatal", nil
	case config.LevelPanic:
		return "panic", nil
	default:
		return "", fmt.Errorf("catalog: log level %v", level)
	}
}

func streamsValue(streams map[string]config.Stream, defaults config.Channel) map[string]any {
	out := map[string]any{}
	for _, id := range sortedKeys(streams) {
		st := streams[id]
		channels := map[string]any{}
		for _, channelID := range sortedKeys(st.Channels) {
			channels[channelID] = channelValue(st.Channels[channelID], defaults)
		}
		item := map[string]any{"channels": channels}
		if st.Name != "" {
			item["name"] = st.Name
		}
		out[id] = item
	}
	return out
}

// channelValue writes the fields that differ from base. False overrides a
// default of true, and an omitted field is how the file inherits the default.
func channelValue(ch, base config.Channel) map[string]any {
	out := map[string]any{}
	if ch.Name != base.Name {
		out["name"] = ch.Name
	}
	if ch.URL != base.URL {
		out["url"] = ch.URL
	}
	if ch.OnDemand != base.OnDemand {
		out["on_demand"] = ch.OnDemand
	}
	if ch.Debug != base.Debug {
		out["debug"] = ch.Debug
	}
	if ch.Audio != base.Audio {
		out["audio"] = ch.Audio
	}
	if ch.InsecureSkipVerify != base.InsecureSkipVerify {
		out["insecure_skip_verify"] = ch.InsecureSkipVerify
	}
	if ch.UDP != base.UDP {
		out["udp"] = ch.UDP
	}
	if ch.Status != base.Status {
		out["status"] = ch.Status
	}
	return out
}

func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".config-*.json")
	if err != nil {
		return fmt.Errorf("catalog: write %s: %w", path, err)
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			os.Remove(tmp)
		}
	}()
	mode := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		f.Close()
		return fmt.Errorf("catalog: write %s: %w", path, err)
	}
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return fmt.Errorf("catalog: write %s: %w", path, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("catalog: write %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("catalog: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("catalog: write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("catalog: write %s: %w", path, err)
	}
	ok = true
	return nil
}

func cloneConfig(in config.Config) config.Config {
	out := in
	out.Server = cloneServer(in.Server)
	out.Streams = make(map[string]config.Stream, len(in.Streams))
	for id, st := range in.Streams {
		out.Streams[id] = cloneStream(st)
	}
	return out
}

func cloneServer(s config.Server) config.Server {
	s.ICEServers = slices.Clone(s.ICEServers)
	s.ICECandidates = slices.Clone(s.ICECandidates)
	s.WebRTCPort = cloneUint16(s.WebRTCPort)
	s.WebRTCPortMin = cloneUint16(s.WebRTCPortMin)
	s.WebRTCPortMax = cloneUint16(s.WebRTCPortMax)
	return s
}

func cloneUint16(p *uint16) *uint16 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneStream(st config.Stream) config.Stream {
	if st.Channels == nil {
		return st
	}
	ch := make(map[string]config.Channel, len(st.Channels))
	for id, c := range st.Channels {
		ch[id] = c
	}
	st.Channels = ch
	return st
}

func sortedKeys[T any](m map[string]T) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}
