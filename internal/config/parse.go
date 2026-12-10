package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strings"
)

// http_dir and http_debug are read so an old file does not warn, then dropped.
// server.defaults is the old name of channel_defaults and is parsed as a
// channel. It becomes the channel default only when the root key is absent.
// When both are present, the root channel_defaults wins and server.defaults
// is discarded with no warning of its own.

func parse(data []byte) (Config, []Warning, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return Config{}, nil, fmt.Errorf("config: empty file")
	}
	root, err := asObject(data, "")
	if err != nil {
		return Config{}, nil, err
	}

	var warnings []Warning
	warnUnknown(root, "", knownRootKeys, &warnings)

	var cfg Config
	cfg.Server.LogLevel = slog.LevelInfo
	cfg.Streams = map[string]Stream{}

	var serverDefaults channelValue
	var hasServerDefaults bool
	if raw, ok := root["server"]; ok {
		cfg.Server, serverDefaults, hasServerDefaults, err = parseServer(raw, &warnings)
		if err != nil {
			return Config{}, nil, err
		}
	}
	if raw, ok := root["channel_defaults"]; ok {
		def, err := parseChannel(raw, "channel_defaults", &warnings)
		if err != nil {
			return Config{}, nil, err
		}
		cfg.ChannelDefaults = def.channel
	} else if hasServerDefaults {
		cfg.ChannelDefaults = serverDefaults.channel
	}
	if raw, ok := root["streams"]; ok {
		cfg.Streams, err = parseStreams(raw, cfg.ChannelDefaults, &warnings)
		if err != nil {
			return Config{}, nil, err
		}
	}

	sort.Slice(warnings, func(i, j int) bool {
		return warnings[i].Path < warnings[j].Path
	})
	return cfg, warnings, nil
}

func parseServer(raw json.RawMessage, warnings *[]Warning) (Server, channelValue, bool, error) {
	keys, err := asObject(raw, "server")
	if err != nil {
		return Server{}, channelValue{}, false, err
	}
	warnUnknown(keys, "server", knownServerKeys, warnings)

	var defaults channelValue
	var hasDefaults bool
	if raw, ok := keys["defaults"]; ok {
		parsed, err := parseChannel(raw, "server.defaults", warnings)
		if err != nil {
			return Server{}, channelValue{}, false, err
		}
		defaults = parsed
		hasDefaults = true
	}

	srv := Server{LogLevel: slog.LevelInfo}
	if raw, ok := keys["debug"]; ok {
		if err := decodeInto(raw, &srv.Debug, "server.debug"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["log_level"]; ok {
		level, err := parseLogLevel(raw, "server.log_level")
		if err != nil {
			return Server{}, channelValue{}, false, err
		}
		srv.LogLevel = level
	}
	if raw, ok := keys["http_auth"]; ok {
		if err := decodeInto(raw, &srv.HTTPAuth, "server.http_auth"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["http_login"]; ok {
		if err := decodeInto(raw, &srv.HTTPLogin, "server.http_login"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["http_password"]; ok {
		if err := decodeInto(raw, &srv.HTTPPassword, "server.http_password"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["http_demo"]; ok {
		if err := decodeInto(raw, &srv.HTTPDemo, "server.http_demo"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["http_port"]; ok {
		if err := decodeInto(raw, &srv.HTTPPort, "server.http_port"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["https"]; ok {
		if err := decodeInto(raw, &srv.HTTPS, "server.https"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["https_port"]; ok {
		if err := decodeInto(raw, &srv.HTTPSPort, "server.https_port"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["https_cert"]; ok {
		if err := decodeInto(raw, &srv.HTTPSCert, "server.https_cert"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["https_key"]; ok {
		if err := decodeInto(raw, &srv.HTTPSKey, "server.https_key"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["https_auto_tls"]; ok {
		if err := decodeInto(raw, &srv.HTTPSAutoTLS, "server.https_auto_tls"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["https_auto_tls_name"]; ok {
		if err := decodeInto(raw, &srv.HTTPSAutoTLSName, "server.https_auto_tls_name"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["rtsp_port"]; ok {
		if err := decodeInto(raw, &srv.RTSPPort, "server.rtsp_port"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["ice_servers"]; ok {
		if err := decodeInto(raw, &srv.ICEServers, "server.ice_servers"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["ice_username"]; ok {
		if err := decodeInto(raw, &srv.ICEUsername, "server.ice_username"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["ice_credential"]; ok {
		if err := decodeInto(raw, &srv.ICECredential, "server.ice_credential"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["ice_candidates"]; ok {
		if err := decodeInto(raw, &srv.ICECandidates, "server.ice_candidates"); err != nil {
			return Server{}, channelValue{}, false, err
		}
	}
	if raw, ok := keys["token"]; ok {
		tok, err := parseToken(raw, warnings)
		if err != nil {
			return Server{}, channelValue{}, false, err
		}
		srv.Token = tok
	}
	if raw, ok := keys["webrtc_port"]; ok {
		n, err := decodeUint16(raw, "server.webrtc_port")
		if err != nil {
			return Server{}, channelValue{}, false, err
		}
		srv.WebRTCPort = n
	}
	if raw, ok := keys["webrtc_port_min"]; ok {
		n, err := decodeUint16(raw, "server.webrtc_port_min")
		if err != nil {
			return Server{}, channelValue{}, false, err
		}
		srv.WebRTCPortMin = n
	}
	if raw, ok := keys["webrtc_port_max"]; ok {
		n, err := decodeUint16(raw, "server.webrtc_port_max")
		if err != nil {
			return Server{}, channelValue{}, false, err
		}
		srv.WebRTCPortMax = n
	}
	if srv.WebRTCPort != nil && (srv.WebRTCPortMin != nil || srv.WebRTCPortMax != nil) {
		return Server{}, channelValue{}, false, fmt.Errorf("config: server: %w", ErrExclusiveWebRTCPort)
	}
	if srv.WebRTCPortMin != nil && srv.WebRTCPortMax != nil && *srv.WebRTCPortMin > *srv.WebRTCPortMax {
		return Server{}, channelValue{}, false, fmt.Errorf("config: server: webrtc_port_min %d is greater than webrtc_port_max %d", *srv.WebRTCPortMin, *srv.WebRTCPortMax)
	}
	return srv, defaults, hasDefaults, nil
}

func parseToken(raw json.RawMessage, warnings *[]Warning) (Token, error) {
	keys, err := asObject(raw, "server.token")
	if err != nil {
		return Token{}, err
	}
	warnUnknown(keys, "server.token", knownTokenKeys, warnings)
	var tok Token
	if raw, ok := keys["enable"]; ok {
		if err := decodeInto(raw, &tok.Enable, "server.token.enable"); err != nil {
			return Token{}, err
		}
	}
	if raw, ok := keys["backend"]; ok {
		if err := decodeInto(raw, &tok.Backend, "server.token.backend"); err != nil {
			return Token{}, err
		}
	}
	return tok, nil
}

func parseStreams(raw json.RawMessage, defaults Channel, warnings *[]Warning) (map[string]Stream, error) {
	keys, err := asObject(raw, "streams")
	if err != nil {
		return nil, err
	}
	ids := sortedKeys(keys)
	streams := make(map[string]Stream, len(ids))
	for _, id := range ids {
		path := joinPath("streams", id)
		obj, err := asObject(keys[id], path)
		if err != nil {
			return nil, err
		}
		warnUnknown(obj, path, knownStreamKeys, warnings)
		stream := Stream{Channels: map[string]Channel{}}
		if raw, ok := obj["name"]; ok {
			if err := decodeInto(raw, &stream.Name, joinPath(path, "name")); err != nil {
				return nil, err
			}
		}
		if raw, ok := obj["channels"]; ok {
			channels, err := parseChannels(raw, joinPath(path, "channels"), defaults, warnings)
			if err != nil {
				return nil, err
			}
			stream.Channels = channels
		}
		streams[id] = stream
	}
	return streams, nil
}

func parseChannels(raw json.RawMessage, path string, defaults Channel, warnings *[]Warning) (map[string]Channel, error) {
	keys, err := asObject(raw, path)
	if err != nil {
		return nil, err
	}
	ids := sortedKeys(keys)
	channels := make(map[string]Channel, len(ids))
	for _, id := range ids {
		ch, err := parseChannel(keys[id], joinPath(path, id), warnings)
		if err != nil {
			return nil, err
		}
		channels[id] = applyChannel(defaults, ch)
	}
	return channels, nil
}

type channelValue struct {
	channel Channel
	present map[string]bool
}

func parseChannel(raw json.RawMessage, path string, warnings *[]Warning) (channelValue, error) {
	keys, err := asObject(raw, path)
	if err != nil {
		return channelValue{}, err
	}
	warnUnknown(keys, path, knownChannelKeys, warnings)
	cv := channelValue{present: map[string]bool{}}
	if err := decodeChannelField(keys, path, "name", &cv.channel.Name, cv.present); err != nil {
		return channelValue{}, err
	}
	if err := decodeChannelField(keys, path, "url", &cv.channel.URL, cv.present); err != nil {
		return channelValue{}, err
	}
	if err := decodeChannelField(keys, path, "on_demand", &cv.channel.OnDemand, cv.present); err != nil {
		return channelValue{}, err
	}
	if err := decodeChannelField(keys, path, "debug", &cv.channel.Debug, cv.present); err != nil {
		return channelValue{}, err
	}
	if err := decodeChannelField(keys, path, "audio", &cv.channel.Audio, cv.present); err != nil {
		return channelValue{}, err
	}
	if err := decodeChannelField(keys, path, "insecure_skip_verify", &cv.channel.InsecureSkipVerify, cv.present); err != nil {
		return channelValue{}, err
	}
	if err := decodeChannelField(keys, path, "udp", &cv.channel.UDP, cv.present); err != nil {
		return channelValue{}, err
	}
	if err := decodeChannelField(keys, path, "status", &cv.channel.Status, cv.present); err != nil {
		return channelValue{}, err
	}
	return cv, nil
}

func decodeChannelField(keys map[string]json.RawMessage, path, name string, dest any, present map[string]bool) error {
	raw, ok := keys[name]
	if !ok {
		return nil
	}
	if err := decodeInto(raw, dest, joinPath(path, name)); err != nil {
		return err
	}
	present[name] = true
	return nil
}

func applyChannel(defaults Channel, ch channelValue) Channel {
	out := defaults
	if ch.present["name"] {
		out.Name = ch.channel.Name
	}
	if ch.present["url"] {
		out.URL = ch.channel.URL
	}
	if ch.present["on_demand"] {
		out.OnDemand = ch.channel.OnDemand
	}
	if ch.present["debug"] {
		out.Debug = ch.channel.Debug
	}
	if ch.present["audio"] {
		out.Audio = ch.channel.Audio
	}
	if ch.present["insecure_skip_verify"] {
		out.InsecureSkipVerify = ch.channel.InsecureSkipVerify
	}
	if ch.present["udp"] {
		out.UDP = ch.channel.UDP
	}
	if ch.present["status"] {
		out.Status = ch.channel.Status
	}
	return out
}

func parseLogLevel(raw json.RawMessage, path string) (slog.Level, error) {
	var name string
	if err := decodeInto(raw, &name, path); err != nil {
		return 0, err
	}
	switch {
	case strings.EqualFold(name, "trace"):
		return LevelTrace, nil
	case strings.EqualFold(name, "debug"):
		return slog.LevelDebug, nil
	case strings.EqualFold(name, "info"):
		return slog.LevelInfo, nil
	case strings.EqualFold(name, "warn"), strings.EqualFold(name, "warning"):
		return slog.LevelWarn, nil
	case strings.EqualFold(name, "error"):
		return slog.LevelError, nil
	case strings.EqualFold(name, "fatal"):
		return LevelFatal, nil
	case strings.EqualFold(name, "panic"):
		return LevelPanic, nil
	default:
		return 0, fmt.Errorf("config: %s: unknown level %q", path, name)
	}
}

func asObject(raw json.RawMessage, path string) (map[string]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, fmt.Errorf("config: empty file")
	}
	if bytes.Equal(raw, []byte("null")) {
		if path == "" {
			return nil, fmt.Errorf("config: expected object")
		}
		return nil, fmt.Errorf("config: %s: expected object", path)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		if path == "" {
			return nil, fmt.Errorf("config: %w", err)
		}
		return nil, fmt.Errorf("config: %s: %w", path, err)
	}
	if obj == nil {
		obj = map[string]json.RawMessage{}
	}
	return obj, nil
}

func decodeInto(raw json.RawMessage, dest any, path string) error {
	if err := json.Unmarshal(raw, dest); err != nil {
		return fmt.Errorf("config: %s: %w", path, err)
	}
	return nil
}

func decodeUint16(raw json.RawMessage, path string) (*uint16, error) {
	var n uint16
	if err := decodeInto(raw, &n, path); err != nil {
		return nil, err
	}
	return &n, nil
}

func warnUnknown(keys map[string]json.RawMessage, path string, known map[string]struct{}, warnings *[]Warning) {
	for _, name := range sortedKeys(keys) {
		if _, ok := known[name]; ok {
			continue
		}
		*warnings = append(*warnings, Warning{
			Path: joinPath(path, name),
			Key:  name,
		})
	}
}

func sortedKeys(keys map[string]json.RawMessage) []string {
	names := make([]string, 0, len(keys))
	for name := range keys {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func joinPath(parent, child string) string {
	if parent == "" {
		return child
	}
	return parent + "." + child
}

func known(names ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(names))
	for _, name := range names {
		set[name] = struct{}{}
	}
	return set
}

var (
	knownRootKeys = known("server", "streams", "channel_defaults")

	knownServerKeys = known(
		"debug",
		"defaults",
		"log_level",
		"http_debug",
		"http_demo",
		"http_dir",
		"http_login",
		"http_password",
		"http_auth",
		"http_port",
		"https",
		"https_auto_tls",
		"https_auto_tls_name",
		"https_cert",
		"https_key",
		"https_port",
		"ice_servers",
		"ice_username",
		"ice_credential",
		"ice_candidates",
		"rtsp_port",
		"token",
		"webrtc_port",
		"webrtc_port_min",
		"webrtc_port_max",
	)

	knownTokenKeys = known("enable", "backend")

	knownStreamKeys = known("name", "channels")

	knownChannelKeys = known(
		"name",
		"url",
		"on_demand",
		"debug",
		"audio",
		"insecure_skip_verify",
		"udp",
		"status",
	)
)
