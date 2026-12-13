// Package source picks the relay.Dialer for a channel URL by its scheme.
//
// rtsp://, rtsps:// and srt:// go to vdk av/relay (DialRTSP, DialSRT), the
// same choice as the default dialer of relay.Options. rtmp:// and dvrip://
// channels load from the config but fail here with ErrNotYet, which relay
// keeps as the stream error, until their input is added (plan stage 5:
// RTMPtoWebRTC internal/server/dial.go, DVRIPtoWebRTC internal/dvrip/dial.go).
package source

import (
	"errors"
	"fmt"
	"strings"

	"github.com/deepch/vdk/av/relay"
)

// ErrNotYet is returned for schemes whose input is not available yet.
var ErrNotYet = errors.New("input is not supported yet")

// Dial is a relay.Dialer that chooses by URL scheme.
func Dial(cfg relay.Config) (relay.Source, error) {
	switch scheme := Scheme(cfg.URL); scheme {
	case "srt":
		return relay.DialSRT(cfg)
	case "rtmp", "rtmps", "dvrip":
		return nil, fmt.Errorf("%s://: %w", scheme, ErrNotYet)
	default:
		return relay.DialRTSP(cfg)
	}
}

// Scheme returns the lower-case scheme of rawURL, or "" if it has none.
func Scheme(rawURL string) string {
	scheme, _, ok := strings.Cut(strings.TrimSpace(rawURL), "://")
	if !ok {
		return ""
	}
	return strings.ToLower(scheme)
}

var _ relay.Dialer = Dial
