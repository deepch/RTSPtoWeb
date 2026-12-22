// Package config loads, checks and saves config.json: the server settings
// and the streams, each with numbered channels.
//
// Load, Parse, Normalize and NormalizeAddr are taken from RTSPtoWebRTC
// internal/config (github.com/deepch/RTSPtoWebRTC 46e6452) and adapted to
// the RTSPtoWeb file format: server + streams{id}.channels{n} +
// channel_defaults. The keys of RTSPtoWeb master are kept, so an old
// config.json is read without changes; see legacy.go for keys that are gone
// and store.go for saving.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"time"
)

// Config is the content of config.json.
type Config struct {
	Server  Server            `json:"server"`
	Streams map[string]Stream `json:"streams"`
	// ChannelDefaults fills what a channel leaves unset, see Effective.
	ChannelDefaults *Channel `json:"channel_defaults,omitempty"`
}

// Server holds the HTTP, authorization and WebRTC settings.
type Server struct {
	// HTTPDemo serves the web UI; false leaves only the API and video.
	HTTPDemo bool `json:"http_demo"`
	// HTTPLogin and HTTPPassword turn on Basic Auth for the API when both
	// are set; HTTPAuth closes the web UI as well. Empty by default.
	HTTPLogin    string `json:"http_login"`
	HTTPPassword string `json:"http_password"`
	HTTPAuth     bool   `json:"http_auth"`
	// HTTPPort is the listen address, ":8083" or "127.0.0.1:8083".
	// A bare port such as "8083" is accepted too.
	HTTPPort         string `json:"http_port"`
	HTTPS            bool   `json:"https"`
	HTTPSPort        string `json:"https_port"`
	HTTPSCert        string `json:"https_cert"`
	HTTPSKey         string `json:"https_key"`
	HTTPSAutoTLS     bool   `json:"https_auto_tls"`
	HTTPSAutoTLSName string `json:"https_auto_tls_name"`
	// LogLevel is one of trace, debug, info, warn, warning, error, fatal,
	// panic (the logrus names used by master). Empty means info.
	LogLevel string `json:"log_level"`
	// ICEServers are server STUN/TURN URLs. Only STUN is shared with the player.
	ICEServers    []string `json:"ice_servers"`
	ICEUsername   string   `json:"ice_username"`
	ICECredential string   `json:"ice_credential"`
	// ICECandidates are public IPs announced as host candidates (1:1 NAT,
	// Docker bridge network, cloud VMs).
	ICECandidates []string `json:"ice_candidates"`
	// Token asks an external backend whether a viewer may watch.
	Token Token `json:"token,omitzero"`
	// WebRTCPortMin and WebRTCPortMax limit the UDP ports used for media.
	WebRTCPortMin uint16 `json:"webrtc_port_min"`
	WebRTCPortMax uint16 `json:"webrtc_port_max"`
	// WebRTCPort puts every WebRTC peer on this one port, UDP and TCP
	// (ICE-TCP for networks that block UDP). One port to forward on a
	// router or publish from Docker. Excludes the min/max range.
	WebRTCPort uint16 `json:"webrtc_port,omitempty"`
	// CrossOriginDomains lists origins allowed by CORS. Empty means any
	// origin, without credentials.
	CrossOriginDomains []string `json:"cross_origin_domains,omitempty"`
	// SaveMaxDuration is the longest recording save/mp4 accepts, a Go
	// duration such as "30m" or "2h". Empty means "1h"; "0" removes the
	// cap (with a warning at load). See SaveMax.
	SaveMaxDuration string `json:"save_max_duration,omitempty"`
	// SaveMaxPerChannel limits the save/mp4 recordings of one channel at
	// once; 0 means 2. SaveMaxTotal limits all of them; 0 means 16. The
	// limits cannot be turned off.
	SaveMaxPerChannel int `json:"save_max_per_channel,omitempty"`
	SaveMaxTotal      int `json:"save_max_total,omitempty"`
	// TrustedProxies lists the proxies, as CIDRs or IPs, whose
	// X-Forwarded-For and X-Real-IP headers name the client sent to the
	// token backend. Missing means DefaultTrustedProxies (a proxy on the
	// same host); an empty list trusts nobody. A pointer, so that an
	// explicit [] survives a save. See Proxies.
	TrustedProxies *[]string `json:"trusted_proxies,omitempty"`
}

// DefaultTrustedProxies are trusted when trusted_proxies is missing, so
// nginx on the same host keeps working.
var DefaultTrustedProxies = []string{"127.0.0.1/32", "::1/128"}

// Proxies parses trusted_proxies, or DefaultTrustedProxies when it is
// missing. A bare IP is a single-address prefix.
func (s Server) Proxies() ([]netip.Prefix, error) {
	list := DefaultTrustedProxies
	if s.TrustedProxies != nil {
		list = *s.TrustedProxies
	}
	out := make([]netip.Prefix, 0, len(list))
	for _, v := range list {
		v = strings.TrimSpace(v)
		if p, err := netip.ParsePrefix(v); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(v)
		if err != nil {
			return nil, fmt.Errorf("config: trusted_proxies: %q is not a CIDR or an IP", v)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// The defaults of the save/mp4 limits.
const (
	DefaultSaveMaxDuration   = time.Hour
	DefaultSaveMaxPerChannel = 2
	DefaultSaveMaxTotal      = 16
)

// SaveMax returns save_max_duration: DefaultSaveMaxDuration when it is
// empty, 0 when the cap is removed. Normalize has checked it.
func (s Server) SaveMax() time.Duration {
	if strings.TrimSpace(s.SaveMaxDuration) == "" {
		return DefaultSaveMaxDuration
	}
	d, _ := time.ParseDuration(strings.TrimSpace(s.SaveMaxDuration))
	return d
}

// SavePerChannel returns save_max_per_channel or its default.
func (s Server) SavePerChannel() int {
	if s.SaveMaxPerChannel <= 0 {
		return DefaultSaveMaxPerChannel
	}
	return s.SaveMaxPerChannel
}

// SaveTotal returns save_max_total or its default.
func (s Server) SaveTotal() int {
	if s.SaveMaxTotal <= 0 {
		return DefaultSaveMaxTotal
	}
	return s.SaveMaxTotal
}

// checkSave checks the save/mp4 limits.
func (s Server) checkSave() error {
	var errs []error
	if v := strings.TrimSpace(s.SaveMaxDuration); v != "" {
		if d, err := time.ParseDuration(v); err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("config: save_max_duration %q is not a duration such as \"1h\" (\"0\" removes the cap)", s.SaveMaxDuration))
		}
	}
	if s.SaveMaxPerChannel < 0 {
		errs = append(errs, errors.New("config: save_max_per_channel must not be negative"))
	}
	if s.SaveMaxTotal < 0 {
		errs = append(errs, errors.New("config: save_max_total must not be negative"))
	}
	return errors.Join(errs...)
}

// Token configures the external authorization backend.
type Token struct {
	Enable  bool   `json:"enable,omitempty"`
	Backend string `json:"backend,omitempty"`
	// CacheTTL is how long a granted answer of the backend is reused, a Go
	// duration. Empty means DefaultTokenCacheTTL; "0" turns the cache off.
	// A revoked token keeps working until its entry expires.
	CacheTTL string `json:"cache_ttl,omitempty"`
}

// DefaultTokenCacheTTL is used when token.cache_ttl is empty.
const DefaultTokenCacheTTL = 10 * time.Second

// TTL returns cache_ttl: DefaultTokenCacheTTL when it is empty, 0 when the
// cache is off. Normalize has checked it.
func (t Token) TTL() time.Duration {
	if strings.TrimSpace(t.CacheTTL) == "" {
		return DefaultTokenCacheTTL
	}
	d, _ := time.ParseDuration(strings.TrimSpace(t.CacheTTL))
	return d
}

// Stream is a named group of channels.
type Stream struct {
	Name     string             `json:"name,omitempty"`
	Channels map[string]Channel `json:"channels,omitempty"`
}

// Channel describes one source. On disk it keeps the master keys: "audio"
// (DisableAudio is its opposite) and "insecure_skip_verify" (InsecureTLS),
// see legacy.go.
type Channel struct {
	// Zero inherits channel_defaults, then the vdk relay defaults.
	RetrySeconds          int
	PacketTimeoutSeconds  int
	RTSPKeepAliveSeconds  int
	WebRTCKeyframeSeconds int
	RTSPDescribeWildcard  bool
	RTSPSetupSeconds      int

	Name     string
	URL      string // rtsp://, rtsps://, srt://, rtmp://, dvrip://
	OnDemand bool   // connect only while somebody watches
	Debug    bool   // log the source dialogue
	// DisableAudio does not set up the audio track.
	DisableAudio bool
	// InsecureTLS accepts any certificate for rtsps:// (self-signed cameras).
	InsecureTLS bool
	// ONVIF is the camera's ONVIF device, used for the poster. Optional.
	ONVIF *ONVIF
	// UDP asks the camera for RTP over UDP instead of TCP.
	UDP bool
	// MaxViewers limits the browsers watching at once; 0 is no limit.
	MaxViewers int
	// Push lists the RTMP servers the channel is published to (stage 9,
	// see push.go). channel_defaults does not fill it.
	Push []Push
}

// DefaultAddr is used when no listen address is configured.
const DefaultAddr = ":8083"

// Load reads and validates a JSON config file. Unknown and retired keys
// are not an error, they are returned as warnings so a typo does not go
// unnoticed.
func Load(path string) (*Config, []string, error) {
	data, err := ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	return Parse(data)
}

// Parse decodes and validates config JSON.
func Parse(data []byte) (*Config, []string, error) {
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, nil, fmt.Errorf("config: %w", err)
	}
	warnings := legacyWarnings(data)
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&strictConfig{}); err != nil {
		warnings = append(warnings, "config: "+err.Error())
	}
	if err := cfg.Normalize(); err != nil {
		return nil, warnings, err
	}
	if strings.TrimSpace(cfg.Server.SaveMaxDuration) != "" && cfg.Server.SaveMax() == 0 {
		warnings = append(warnings, "config: save_max_duration is 0, save/mp4 recordings have no length limit")
	}
	return &cfg, warnings, nil
}

// Normalize fills defaults and checks the values.
func (c *Config) Normalize() error {
	c.Server.HTTPPort = NormalizeAddr(c.Server.HTTPPort)
	if c.Streams == nil {
		c.Streams = map[string]Stream{}
	}
	lo, hi := c.Server.WebRTCPortMin, c.Server.WebRTCPortMax
	if (lo == 0) != (hi == 0) || lo > hi || (lo != 0 && lo == hi) {
		return fmt.Errorf("config: webrtc_port_min (%d) and webrtc_port_max (%d) must be set together and min < max", lo, hi)
	}
	if c.Server.WebRTCPort != 0 && lo != 0 {
		return errors.New("config: set either webrtc_port or webrtc_port_min/webrtc_port_max, not both")
	}
	var errs []error
	if _, err := ParseLogLevel(c.Server.LogLevel); err != nil {
		errs = append(errs, err)
	}
	if err := c.Server.checkSave(); err != nil {
		errs = append(errs, err)
	}
	if _, err := c.Server.Proxies(); err != nil {
		errs = append(errs, err)
	}
	if v := strings.TrimSpace(c.Server.Token.CacheTTL); v != "" {
		if d, err := time.ParseDuration(v); err != nil || d < 0 {
			errs = append(errs, fmt.Errorf("config: token.cache_ttl %q is not a duration such as \"10s\" (\"0\" turns the cache off)", c.Server.Token.CacheTTL))
		}
	}
	for _, id := range slices.Sorted(maps.Keys(c.Streams)) {
		if err := c.CheckStream(id, c.Streams[id]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// CheckStream checks one stream and its channels, as Normalize does for the
// file. The API calls it before it adds or replaces a stream.
func (c *Config) CheckStream(id string, s Stream) error {
	var errs []error
	if strings.TrimSpace(id) == "" {
		errs = append(errs, errors.New("config: stream with empty id"))
	}
	for _, n := range slices.Sorted(maps.Keys(s.Channels)) {
		if err := c.CheckChannel(id, n, s.Channels[n]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// CheckChannel checks one channel with channel_defaults applied.
func (c *Config) CheckChannel(streamID, id string, ch Channel) error {
	ch = c.Effective(ch)
	var errs []error
	if strings.TrimSpace(ch.URL) == "" {
		errs = append(errs, fmt.Errorf("config: stream %q channel %q has no url", streamID, id))
	}
	if ch.ONVIF != nil && !validONVIFHost(ch.ONVIF.Host) {
		errs = append(errs, fmt.Errorf("config: stream %q channel %q: onvif host must be a host[:port] or an http(s) URL without user information", streamID, id))
	}
	if ch.RTSPSetupSeconds < 0 || ch.RTSPSetupSeconds > 120 || ch.RTSPKeepAliveSeconds < 0 || ch.RTSPKeepAliveSeconds > 120 {
		errs = append(errs, fmt.Errorf("config: stream %q channel %q: RTSP setup and keep-alive must be 0 to 120 seconds", streamID, id))
	}
	if ch.WebRTCKeyframeSeconds < 0 || ch.WebRTCKeyframeSeconds > 120 {
		errs = append(errs, fmt.Errorf("config: stream %q channel %q: WebRTC keyframe timeout must be 0 to 120 seconds", streamID, id))
	}
	if ch.RetrySeconds < 0 || ch.RetrySeconds > 3600 || ch.PacketTimeoutSeconds < 0 || ch.PacketTimeoutSeconds > 3600 {
		errs = append(errs, fmt.Errorf("config: stream %q channel %q: retry and packet timeout must be 0 to 3600 seconds", streamID, id))
	}
	if ch.MaxViewers < 0 {
		errs = append(errs, fmt.Errorf("config: stream %q channel %q: max_viewers must not be negative", streamID, id))
	}
	for i, p := range ch.Push {
		if err := p.Check(); err != nil {
			errs = append(errs, fmt.Errorf("config: stream %q channel %q: push %d: %w", streamID, id, i, err))
		}
	}
	return errors.Join(errs...)
}

// Effective returns ch with channel_defaults applied: a default fills an
// empty string or zero number, a flag is on when the channel or the
// defaults turn it on, and audio is on when either has "audio": true. The
// push targets are the channel's own: one stream key belongs to one
// channel.
//
// This differs from master on purpose: there mergo let a set default
// replace the channel's own value. Here name, url and max_viewers of the
// channel win over channel_defaults.
func (c *Config) Effective(ch Channel) Channel {
	d := c.ChannelDefaults
	if d == nil {
		return ch
	}
	if ch.Name == "" {
		ch.Name = d.Name
	}
	if ch.URL == "" {
		ch.URL = d.URL
	}
	if ch.RetrySeconds == 0 {
		ch.RetrySeconds = d.RetrySeconds
	}
	ch.RTSPDescribeWildcard = ch.RTSPDescribeWildcard || d.RTSPDescribeWildcard
	if ch.RTSPSetupSeconds == 0 {
		ch.RTSPSetupSeconds = d.RTSPSetupSeconds
	}
	if ch.WebRTCKeyframeSeconds == 0 {
		ch.WebRTCKeyframeSeconds = d.WebRTCKeyframeSeconds
	}
	if ch.RTSPKeepAliveSeconds == 0 {
		ch.RTSPKeepAliveSeconds = d.RTSPKeepAliveSeconds
	}
	if ch.PacketTimeoutSeconds == 0 {
		ch.PacketTimeoutSeconds = d.PacketTimeoutSeconds
	}
	if ch.MaxViewers == 0 {
		ch.MaxViewers = d.MaxViewers
	}
	ch.OnDemand = ch.OnDemand || d.OnDemand
	ch.Debug = ch.Debug || d.Debug
	ch.InsecureTLS = ch.InsecureTLS || d.InsecureTLS
	ch.UDP = ch.UDP || d.UDP
	ch.DisableAudio = ch.DisableAudio && d.DisableAudio
	return ch
}

// NormalizeAddr turns "8083" into ":8083" and "" into DefaultAddr.
func NormalizeAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return DefaultAddr
	}
	if !strings.Contains(addr, ":") {
		return ":" + addr
	}
	return addr
}

// ParseLogLevel maps the log_level names of master (logrus) to slog.
func ParseLogLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "trace", "debug":
		return slog.LevelDebug, nil
	case "", "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error", "fatal", "panic":
		return slog.LevelError, nil
	}
	return slog.LevelInfo, fmt.Errorf("config: unknown log_level %q", s)
}
