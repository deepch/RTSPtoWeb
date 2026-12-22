// dvrip:// input (Xiongmai DVR-IP cameras).
//
// Source: github.com/deepch/DVRIPtoWebRTC internal/dvrip/dial.go @ 9ccb5a9.
// The sample was written for vdk v0.0.32, whose format/dvrip client pushed
// packets and signals on channels and left Packet.Time at 0. vdk v0.0.35
// has a demuxer client instead (Streams, ReadPacket, ErrCodecDataChange,
// increasing Time), so the read loop follows vdk example/dvrip-to-webrtc
// and the sample's signal translation and time stamping are gone. URL
// check, redaction, timeouts and the warning about ignored options are the
// sample's.

package source

import (
	"context"

	"fmt"
	"log/slog"
	"net/url"

	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	vdkdvrip "github.com/deepch/vdk/format/dvrip"
)

// DVRIP timeouts: the sample's 3 s for the dial and every read and write,
// and the RTMP setup bound for the first codecs.
const (
	dvripDialTimeout  = 3 * time.Second
	dvripTimeout      = 3 * time.Second
	dvripSetupTimeout = 10 * time.Second
)

// dvripDial is vdkdvrip.DialContext; tests replace it.
var dvripDial = func(ctx context.Context, uri string, opts vdkdvrip.Options) (av.DemuxCloser, error) {
	return vdkdvrip.DialContext(ctx, uri, opts)
}

// DialDVRIP connects to cfg.URL with the vdk DVRIP client and returns once
// the codecs are known.
func DialDVRIP(cfg relay.Config) (relay.Source, error) {
	noteIgnored(cfg)
	if err := checkDVRIPURL(cfg.URL); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), dvripSetupTimeout)
	c, err := dvripDial(ctx, cfg.URL, vdkdvrip.Options{
		DialTimeout:  dvripDialTimeout,
		Timeout:      dvripTimeout,
		DisableAudio: cfg.DisableAudio,
	})
	cancel()
	if err != nil {
		return nil, fmt.Errorf("dvrip %s: %w", redact(cfg.URL, "dvrip URL"), err)
	}
	codecs, err := streamsWithin(c, dvripSetupTimeout)
	if err != nil {
		return nil, fmt.Errorf("dvrip %s: %w", redact(cfg.URL, "dvrip URL"), err)
	}
	return newDemuxSource(c, codecs), nil
}

// noteIgnored warns once when a config asks for options the DVRIP client
// cannot apply.
func noteIgnored(cfg relay.Config) {
	if !cfg.UDP && !cfg.InsecureTLS {
		return
	}
	ignoreOnce.Do(func() {
		slog.Warn("dvrip: udp and insecure_skip_verify do not apply; the vdk client uses TCP and has no TLS")
	})
}

var ignoreOnce sync.Once

func checkDVRIPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "dvrip") || u.Hostname() == "" {
		return fmt.Errorf("dvrip: want a dvrip://host[:port]/stream URL, got %s", redact(raw, "dvrip URL"))
	}
	return nil
}

var _ relay.Dialer = DialDVRIP
