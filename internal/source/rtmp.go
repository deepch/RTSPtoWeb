// rtmp:// and rtmps:// input.
//
// Source: github.com/deepch/RTMPtoWebRTC internal/server/dial.go @ ea16376,
// moved here with only renames (Dial → DialRTMP, session → rtmpSession) and
// the setup wait shared with dvrip.go (setup.go).

package source

import (
	"crypto/tls"
	"fmt"
	"net"
	"slices"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/rtmp"
)

// RTMP timeouts. Same bounds as vdk av/relay uses for RTSP: a dial that
// hangs and a publisher that never sends codecs must not block a viewer
// forever.
const (
	rtmpDialTimeout  = 3 * time.Second
	rtmpSetupTimeout = 10 * time.Second
)

// DialRTMP opens an RTMP or RTMPS play session as a relay.Source.
// av/relay's default dialer speaks RTSP and SRT only. format/rtmp is the
// client, in the same shape: codecs, a packet channel and a stop signal.
func DialRTMP(cfg relay.Config) (relay.Source, error) {
	// format/rtmp has one package-level debug flag, not one per connection.
	if cfg.Debug {
		rtmp.Debug = true
	}
	conn, err := dialRTMPConn(cfg.URL, rtmpDialTimeout, cfg.InsecureTLS)
	if err != nil {
		return nil, fmt.Errorf("rtmp %s: %w", redact(cfg.URL, "rtmp URL"), err)
	}
	streams, err := streamsWithin(conn, rtmpSetupTimeout)
	if err != nil {
		return nil, fmt.Errorf("rtmp %s: %w", redact(cfg.URL, "rtmp URL"), err)
	}

	codecs, remap := projectCodecs(streams, cfg.DisableAudio)
	s := &rtmpSession{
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

// dialRTMPConn connects and leaves the RTMP handshake to Streams/ReadPacket.
// rtmps with insecure accepts any certificate; otherwise the name is checked.
func dialRTMPConn(raw string, timeout time.Duration, insecure bool) (*rtmp.Conn, error) {
	u, err := rtmp.ParseURL(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "rtmp" && u.Scheme != "rtmps" {
		return nil, fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	d := net.Dialer{Timeout: timeout}
	var nc net.Conn
	if u.Scheme == "rtmps" {
		td := tls.Dialer{NetDialer: &d, Config: &tls.Config{
			ServerName:         u.Hostname(),
			InsecureSkipVerify: insecure,
		}}
		nc, err = td.Dial("tcp", u.Host)
	} else {
		nc, err = d.Dial("tcp", u.Host)
	}
	if err != nil {
		return nil, err
	}
	conn := rtmp.NewConn(nc)
	conn.URL = u
	return conn, nil
}

// projectCodecs drops audio when the stream asks for it and returns the
// original index of each kept codec. Packet.Idx from format/rtmp indexes
// the publisher's list, so the reader remaps it onto the list the hub sees.
func projectCodecs(codecs []av.CodecData, disableAudio bool) (out []av.CodecData, remap []int) {
	remap = make([]int, len(codecs))
	for i, c := range codecs {
		remap[i] = -1
		if disableAudio && (c == nil || !c.Type().IsVideo()) {
			continue
		}
		remap[i] = len(out)
		out = append(out, c)
	}
	return out, remap
}

// rtmpSession is one playing RTMP connection.
type rtmpSession struct {
	mu     sync.Mutex
	conn   *rtmp.Conn
	codecs []av.CodecData
	remap  []int

	packets chan *av.Packet
	signals chan int
	done    chan struct{}
	once    sync.Once
}

func (s *rtmpSession) read() {
	for {
		pkt, err := s.conn.ReadPacket()
		if err != nil {
			s.signal(relay.SignalStop)
			return
		}
		if !s.mapTrack(&pkt) {
			continue
		}
		cp := pkt
		select {
		case s.packets <- &cp:
		case <-s.done:
			return
		}
	}
}

// A packet may arrive without a matching track in the initial metadata.
func (s *rtmpSession) mapTrack(pkt *av.Packet) bool {
	idx := int(pkt.Idx)
	if idx < 0 || idx >= len(s.remap) || s.remap[idx] < 0 {
		return false
	}
	pkt.Idx = int8(s.remap[idx])
	return true
}

func (s *rtmpSession) signal(sig int) {
	select {
	case s.signals <- sig:
	case <-s.done:
	}
}

func (s *rtmpSession) Codecs() []av.CodecData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.codecs)
}

func (s *rtmpSession) Packets() <-chan *av.Packet { return s.packets }
func (s *rtmpSession) Signals() <-chan int        { return s.signals }

// Close ends the session. Closing the socket unblocks ReadPacket.
func (s *rtmpSession) Close() {
	s.once.Do(func() {
		close(s.done)
		s.mu.Lock()
		c := s.conn
		s.mu.Unlock()
		if c != nil {
			c.Close()
		}
	})
}

var _ relay.Dialer = DialRTMP
