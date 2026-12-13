// Package source picks the relay.Dialer for a channel URL by its scheme.
//
// rtsp://, rtsps:// and srt:// go to vdk av/relay (DialRTSP, DialSRT), the
// same choice as the default dialer of relay.Options. rtmp:// and rtmps://
// go to DialRTMP over vdk format/rtmp (from RTMPtoWebRTC
// internal/server/dial.go @ ea16376), dvrip:// to DialDVRIP over vdk
// format/dvrip (from DVRIPtoWebRTC internal/dvrip/dial.go @ 9ccb5a9).
package source

import (
	"strings"

	"github.com/deepch/vdk/av/relay"
)

// The dialers by scheme; tests replace them.
var (
	dialRTSP  relay.Dialer = relay.DialRTSP
	dialSRT   relay.Dialer = relay.DialSRT
	dialRTMP  relay.Dialer = DialRTMP
	dialDVRIP relay.Dialer = DialDVRIP
)

// Dial is a relay.Dialer that chooses by URL scheme.
func Dial(cfg relay.Config) (relay.Source, error) {
	switch Scheme(cfg.URL) {
	case "srt":
		return dialSRT(cfg)
	case "rtmp", "rtmps":
		return dialRTMP(cfg)
	case "dvrip":
		return dialDVRIP(cfg)
	default:
		return dialRTSP(cfg)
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
