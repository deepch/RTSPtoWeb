// Package source opens a channel URL for a relay hub.
//
// rtmp:// is read with format/rtmp.DialTimeout. rtsp:// and rtsps:// use
// relay.DialRTSP. Any other scheme is an error. format/rtspv2 is not used.
package source

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/rtmp"
)

const (
	// dialTimeout is the TCP dial limit for rtmp://.
	// relay.DialRTSP uses the same 3s limit for rtsp:// and rtsps://.
	dialTimeout = 3 * time.Second
	// setupTimeout bounds Streams. A silent server must not hold Hub.Wait
	// longer than the relay codec wait.
	setupTimeout = 10 * time.Second
)

// Dial opens cfg.URL. It is a relay.Dialer.
func Dial(cfg relay.Config) (relay.Source, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("source: parse url: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "rtmp":
		return dialRTMP(cfg)
	case "rtsp", "rtsps":
		return relay.DialRTSP(cfg)
	default:
		if u.Scheme == "" {
			return nil, fmt.Errorf("source: url %q has no scheme", cfg.URL)
		}
		return nil, fmt.Errorf("source: unsupported scheme %q", u.Scheme)
	}
}

func dialRTMP(cfg relay.Config) (relay.Source, error) {
	conn, err := rtmp.DialTimeout(cfg.URL, dialTimeout)
	if err != nil {
		return nil, fmt.Errorf("source: rtmp %s: %w", redact(cfg.URL), err)
	}

	type result struct {
		codecs []av.CodecData
		err    error
	}
	done := make(chan result, 1)
	go func() {
		codecs, err := conn.Streams()
		done <- result{codecs, err}
	}()

	var r result
	select {
	case r = <-done:
	case <-time.After(setupTimeout):
		conn.Close()
		<-done
		r.err = errors.New("rtmp: setup timed out")
	}
	if r.err != nil {
		conn.Close()
		return nil, fmt.Errorf("source: rtmp %s: %w", redact(cfg.URL), r.err)
	}

	codecs, remap := filterAudio(r.codecs, cfg.DisableAudio)
	s := &rtmpSource{
		conn:    conn,
		codecs:  codecs,
		remap:   remap,
		packets: make(chan *av.Packet, 64),
		signals: make(chan int, 4),
		done:    make(chan struct{}),
	}
	go s.read()
	return s, nil
}

// filterAudio drops audio codecs when the channel set audio to false.
// Packet.Idx has to keep indexing the slice Codecs returns.
func filterAudio(codecs []av.CodecData, drop bool) ([]av.CodecData, []int8) {
	remap := make([]int8, len(codecs))
	if !drop {
		for i := range remap {
			remap[i] = int8(i)
		}
		return slices.Clone(codecs), remap
	}
	out := make([]av.CodecData, 0, len(codecs))
	for i, c := range codecs {
		if c != nil && c.Type().IsAudio() {
			remap[i] = -1
			continue
		}
		remap[i] = int8(len(out))
		out = append(out, c)
	}
	return out, remap
}

// rtmpSource is a playing RTMP connection.
type rtmpSource struct {
	mu      sync.Mutex
	conn    *rtmp.Conn
	codecs  []av.CodecData
	remap   []int8
	packets chan *av.Packet
	signals chan int
	done    chan struct{}
	once    sync.Once
}

func (s *rtmpSource) read() {
	for {
		pkt, err := s.conn.ReadPacket()
		if err != nil {
			s.signal(relay.SignalStop)
			return
		}
		idx := int(pkt.Idx)
		if idx < 0 || idx >= len(s.remap) || s.remap[idx] < 0 {
			continue
		}
		pkt.Idx = s.remap[idx]
		p := pkt
		select {
		case s.packets <- &p:
		case <-s.done:
			return
		}
	}
}

func (s *rtmpSource) signal(sig int) {
	select {
	case s.signals <- sig:
	case <-s.done:
	}
}

func (s *rtmpSource) Codecs() []av.CodecData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.codecs)
}

func (s *rtmpSource) Packets() <-chan *av.Packet { return s.packets }
func (s *rtmpSource) Signals() <-chan int        { return s.signals }

// Close ends the session. The reader exits on the closed connection.
func (s *rtmpSource) Close() {
	s.once.Do(func() {
		close(s.done)
		s.conn.Close()
	})
}

func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "rtmp URL"
	}
	return u.Redacted()
}
