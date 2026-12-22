package source

import (
	"errors"
	"slices"
	"sync"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	vdkdvrip "github.com/deepch/vdk/format/dvrip"
	"github.com/deepch/vdk/format/rtsp"
)

func newDemuxSource(c av.DemuxCloser, codecs []av.CodecData) *demuxSource {
	s := &demuxSource{
		c:       c,
		codecs:  codecs,
		packets: make(chan *av.Packet, 64),
		signals: make(chan int, 4),
		done:    make(chan struct{}),
	}
	go s.read()
	return s
}

// demuxSource is a demuxer seen as a relay.Source.
type demuxSource struct {
	c       av.DemuxCloser
	mu      sync.Mutex
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
	done    chan struct{}
	once    sync.Once
}

func (s *demuxSource) read() {
	c := s.c
	for {
		pkt, err := c.ReadPacket()
		if client, ok := c.(*rtsp.Client); ok && errors.Is(err, rtsp.ErrCodecDataChange) {
			next, e := client.HandleCodecDataChange()
			if e != nil {
				s.signal(relay.SignalStop)
				return
			}
			// The new client shares the transport and bitrate window with the original.
			c = next
		} else if !errors.Is(err, vdkdvrip.ErrCodecDataChange) {
			if err != nil {
				s.signal(relay.SignalStop)
				return
			}
			select {
			case s.packets <- &pkt:
			case <-s.done:
				return
			}
			continue
		}
		codecs, err := c.Streams()
		if err != nil {
			s.signal(relay.SignalStop)
			return
		}
		s.mu.Lock()
		s.codecs = codecs
		s.mu.Unlock()
		s.signal(relay.SignalCodecUpdate)
	}
}

func (s *demuxSource) signal(sig int) {
	select {
	case s.signals <- sig:
	case <-s.done:
	}
}

func (s *demuxSource) Codecs() []av.CodecData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.codecs)
}

func (s *demuxSource) Packets() <-chan *av.Packet { return s.packets }
func (s *demuxSource) Signals() <-chan int        { return s.signals }

// Close ends the session. Closing the TCP connection unblocks ReadPacket.
func (s *demuxSource) Close() {
	s.once.Do(func() {
		close(s.done)
		s.c.Close()
	})
}
