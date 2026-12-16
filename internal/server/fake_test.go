package server

import (
	"io"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
)

func testCodec(t *testing.T) h264parser.CodecData {
	t.Helper()
	sps := []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	pps := []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	cd, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return cd
}

func avcc(nal []byte) []byte {
	n := len(nal)
	b := []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
	return append(b, nal...)
}

// videoPackets returns n frames at 40ms. Every gop-th frame is a key frame.
func videoPackets(n, gop int) []av.Packet {
	pkts := make([]av.Packet, n)
	for i := range pkts {
		nal := []byte{0x41, 0x9a, byte(i)}
		key := gop > 0 && i%gop == 0
		if key {
			nal = []byte{0x65, 0x88, 0x84}
		}
		pkts[i] = av.Packet{
			IsKeyFrame: key,
			Data:       avcc(nal),
			Time:       time.Duration(i) * 40 * time.Millisecond,
			Duration:   40 * time.Millisecond,
		}
	}
	return pkts
}

type sliceSource struct {
	codecs []av.CodecData
	pkts   []av.Packet
	n      int
}

func (s *sliceSource) Codecs() ([]av.CodecData, error) {
	return s.codecs, nil
}

func (s *sliceSource) Next() (av.Packet, error) {
	if s.n >= len(s.pkts) {
		return av.Packet{}, io.EOF
	}
	pkt := s.pkts[s.n]
	s.n++
	return pkt, nil
}

func fakeVideo(t *testing.T, n, gop int) *sliceSource {
	t.Helper()
	return &sliceSource{
		codecs: []av.CodecData{testCodec(t)},
		pkts:   videoPackets(n, gop),
	}
}
