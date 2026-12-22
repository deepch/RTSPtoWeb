package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
)

// Keys of RTSPtoWeb master that do nothing now. Parse warns about them,
// the decoded Config has no place for them, so Save drops them.
var retiredServerKeys = map[string]string{
	"rtsp_port":  "the RTSP restream server is removed",
	"http_dir":   "the web UI is built into the binary",
	"http_debug": "HTTP debug logging is removed, use log_level",
	"debug":      "use log_level",
	"defaults":   "it never had an effect, use channel_defaults",
}

// legacyWarnings lists the retired keys found in data.
func legacyWarnings(data []byte) []string {
	var file struct {
		Server map[string]json.RawMessage `json:"server"`
	}
	if json.Unmarshal(data, &file) != nil {
		return nil
	}
	var warnings []string
	for key, why := range retiredServerKeys {
		if _, ok := file.Server[key]; ok {
			warnings = append(warnings, fmt.Sprintf("config: server.%s is ignored and will be dropped on save: %s", key, why))
		}
	}
	sort.Strings(warnings)
	return warnings
}

// fileChannel is a channel as config.json stores it, with the keys of
// master: "audio" turns audio on, "insecure_skip_verify" is InsecureTLS.
type fileChannel struct {
	RetrySeconds          int  `json:"retry_seconds,omitempty"`
	PacketTimeoutSeconds  int  `json:"packet_timeout_seconds,omitempty"`
	RTSPKeepAliveSeconds  int  `json:"rtsp_keep_alive_seconds,omitempty"`
	WebRTCKeyframeSeconds int  `json:"webrtc_keyframe_seconds,omitempty"`
	RTSPDescribeWildcard  bool `json:"rtsp_describe_wildcard,omitempty"`
	RTSPSetupSeconds      int  `json:"rtsp_setup_seconds,omitempty"`

	Name               string `json:"name,omitempty"`
	URL                string `json:"url,omitempty"`
	OnDemand           bool   `json:"on_demand,omitempty"`
	Debug              bool   `json:"debug,omitempty"`
	InsecureSkipVerify bool   `json:"insecure_skip_verify,omitempty"`
	Audio              bool   `json:"audio,omitempty"`
	UDP                bool   `json:"udp,omitempty"`
	ONVIF              *ONVIF `json:"onvif,omitempty"`
	MaxViewers         int    `json:"max_viewers,omitempty"`
	Push               []Push `json:"push,omitempty"`
}

// MarshalJSON writes the master keys. Like Save, it leaves & < > in URLs
// as they are: the output of a Marshaler is not unescaped later.
func (c Channel) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	err := enc.Encode(fileChannel{
		RetrySeconds:          c.RetrySeconds,
		PacketTimeoutSeconds:  c.PacketTimeoutSeconds,
		RTSPKeepAliveSeconds:  c.RTSPKeepAliveSeconds,
		WebRTCKeyframeSeconds: c.WebRTCKeyframeSeconds,
		RTSPDescribeWildcard:  c.RTSPDescribeWildcard,
		RTSPSetupSeconds:      c.RTSPSetupSeconds,

		Name:               c.Name,
		URL:                c.URL,
		OnDemand:           c.OnDemand,
		Debug:              c.Debug,
		InsecureSkipVerify: c.InsecureTLS,
		Audio:              !c.DisableAudio,
		UDP:                c.UDP,
		ONVIF:              c.ONVIF,
		MaxViewers:         c.MaxViewers,
		Push:               c.Push,
	})
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), err
}

// UnmarshalJSON reads the master keys. As in master, a channel without
// "audio": true has no audio.
func (c *Channel) UnmarshalJSON(data []byte) error {
	var f fileChannel
	if err := json.Unmarshal(data, &f); err != nil {
		return err
	}
	*c = Channel{
		RetrySeconds:          f.RetrySeconds,
		PacketTimeoutSeconds:  f.PacketTimeoutSeconds,
		RTSPKeepAliveSeconds:  f.RTSPKeepAliveSeconds,
		WebRTCKeyframeSeconds: f.WebRTCKeyframeSeconds,
		RTSPDescribeWildcard:  f.RTSPDescribeWildcard,
		RTSPSetupSeconds:      f.RTSPSetupSeconds,

		Name:         f.Name,
		URL:          f.URL,
		OnDemand:     f.OnDemand,
		Debug:        f.Debug,
		InsecureTLS:  f.InsecureSkipVerify,
		DisableAudio: !f.Audio,
		UDP:          f.UDP,
		ONVIF:        f.ONVIF,
		MaxViewers:   f.MaxViewers,
		Push:         f.Push,
	}
	return nil
}

// strictConfig mirrors Config without custom decoders and with the retired
// keys, so DisallowUnknownFields reports only keys that were never valid.
type strictConfig struct {
	Server struct {
		Server
		RTSPPort  json.RawMessage `json:"rtsp_port"`
		HTTPDir   json.RawMessage `json:"http_dir"`
		HTTPDebug json.RawMessage `json:"http_debug"`
		Debug     json.RawMessage `json:"debug"`
		Defaults  json.RawMessage `json:"defaults"`
	} `json:"server"`
	Streams map[string]struct {
		Name     string                 `json:"name"`
		Channels map[string]fileChannel `json:"channels"`
	} `json:"streams"`
	ChannelDefaults *fileChannel `json:"channel_defaults"`
}
