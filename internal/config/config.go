// Package config reads an RTSPtoWeb config.json.
//
// An old file that omits udp and webrtc_port is valid. http_dir and http_debug
// are accepted and ignored. server.defaults is the old channel_defaults: it
// applies when the root key is absent, and it is read and dropped when both
// are set. debug and log_level are parsed into slog values; this package does
// not install a logger.
//
// webrtc_port is mutually exclusive with webrtc_port_min and webrtc_port_max.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
)

// Levels for the legacy log_level names that slog does not define.
// Trace sits below debug, and fatal and panic sit above error.
const (
	LevelTrace slog.Level = slog.LevelDebug - 4
	LevelFatal slog.Level = slog.LevelError + 4
	LevelPanic slog.Level = slog.LevelError + 8
)

// ErrExclusiveWebRTCPort is returned when webrtc_port is set together with
// webrtc_port_min or webrtc_port_max.
var ErrExclusiveWebRTCPort = errors.New("webrtc_port is mutually exclusive with webrtc_port_min and webrtc_port_max")

// Warning is a key the parser does not use. Parsing still succeeds.
// Path is the dotted key, such as "server.also_nope".
type Warning struct {
	Path string
	Key  string
}

// String reports the unknown key path.
func (w Warning) String() string {
	return fmt.Sprintf("unknown config key %s", w.Path)
}

// Config is a config.json document.
// Channel values that are present override ChannelDefaults, including false
// and an empty string. Omitted channel fields keep the default.
type Config struct {
	Server          Server
	Streams         map[string]Stream
	ChannelDefaults Channel
}

// Server is the server object.
// Debug and LogLevel are the slog-facing values of debug and log_level.
// Debug false is the legacy switch that discarded log output. LogLevel is the
// level. An omitted log_level is slog.LevelInfo.
type Server struct {
	Debug    bool
	LogLevel slog.Level

	HTTPAuth     bool
	HTTPLogin    string
	HTTPPassword string
	HTTPDemo     bool
	HTTPPort     string

	HTTPS            bool
	HTTPSPort        string
	HTTPSCert        string
	HTTPSKey         string
	HTTPSAutoTLS     bool
	HTTPSAutoTLSName string

	RTSPPort string

	ICEServers    []string
	ICEUsername   string
	ICECredential string
	ICECandidates []string

	Token Token

	// WebRTCPort is webrtc_port. Nil means the key was omitted.
	// It cannot be combined with WebRTCPortMin or WebRTCPortMax.
	WebRTCPort *uint16
	// WebRTCPortMin is webrtc_port_min. Nil means the key was omitted.
	WebRTCPortMin *uint16
	// WebRTCPortMax is webrtc_port_max. Nil means the key was omitted.
	WebRTCPortMax *uint16
}

// Token is the server.token object.
type Token struct {
	Enable  bool
	Backend string
}

// Stream is one entry of streams.
type Stream struct {
	Name     string
	Channels map[string]Channel
}

// Channel is one stream channel, or the channel_defaults object.
// UDP is the udp key. It is false when the key is omitted on both the
// channel and channel_defaults.
type Channel struct {
	Name               string
	URL                string
	OnDemand           bool
	Debug              bool
	Audio              bool
	InsecureSkipVerify bool
	UDP                bool
	Status             int
}

// Load reads a config.json file.
func Load(path string) (Config, []Warning, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	return Parse(data)
}

// Parse reads a config.json document.
// Warnings are unknown keys. On error the config and warnings are zero.
func Parse(data []byte) (Config, []Warning, error) {
	return parse(data)
}
