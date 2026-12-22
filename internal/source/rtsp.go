package source

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/rtsp"
)

// RTSPDialer keeps the stock relay for unmodified channels. An override
// applies only to this channel and its reconnects, never to other cameras.
func RTSPDialer(setup, keepAlive time.Duration, describeWildcard bool) relay.Dialer {
	if setup == 0 && keepAlive == 0 && !describeWildcard {
		return Dial
	}
	if setup == 0 {
		setup = 10 * time.Second
	}
	if keepAlive == 0 {
		keepAlive = 10 * time.Second
	}
	return func(cfg relay.Config) (relay.Source, error) {
		var tc *tls.Config
		if cfg.InsecureTLS {
			tc = &tls.Config{InsecureSkipVerify: true}
		}
		c, err := rtsp.DialTLSTimeout(cfg.URL, 3*time.Second, tc)
		if err != nil {
			var parseErr *url.Error
			if errors.As(err, &parseErr) {
				return nil, errors.New("invalid RTSP URL")
			}
			return nil, fmt.Errorf("RTSP dial: %w", err)
		}
		c.UseDescribeForWildcard = describeWildcard
		c.RtspTimeout = setup
		c.RtpKeepAliveTimeout = keepAlive
		c.DisableAudio = cfg.DisableAudio
		c.DebugRtsp = cfg.Debug
		c.TransportUDP = cfg.UDP
		c.SkipErrRtpBlock = true
		codecs, err := streamsWithin(c, setup)
		if err != nil {
			return nil, fmt.Errorf("RTSP setup: %w", err)
		}
		c.RtspTimeout = 10 * time.Second
		return &rtspSession{newDemuxSource(c, codecs), c}, nil
	}
}

type rtspSession struct {
	*demuxSource
	client *rtsp.Client
}

func (s *rtspSession) Bitrate() int64 { return s.client.Bitrate() }
