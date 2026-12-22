package server

import (
	"bytes"
	"testing"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
)

func TestSameCodecs(t *testing.T) {
	h264, aac := h264Codec(t), aacCodec(t)
	// The same SPS/PPS parsed again, as after a camera reconnect.
	again := h264Codec(t)
	// Another resolution: the SPS of a 1280x720 high profile stream.
	sps := []byte{0x67, 0x64, 0x00, 0x1f, 0xac, 0xd9, 0x40, 0x50, 0x05, 0xbb, 0x01, 0x10, 0x00, 0x00, 0x03, 0x00, 0x10, 0x00, 0x00, 0x03, 0x03, 0xc0, 0xf1, 0x83, 0x19, 0x60}
	other, err := h264parser.NewCodecDataFromSPSAndPPS(sps, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(other.SPS(), testSPS) {
		t.Fatal("test SPS are equal")
	}
	for _, tc := range []struct {
		name string
		a, b []av.CodecData
		want bool
	}{
		{"same", []av.CodecData{h264, aac}, []av.CodecData{again, aac}, true},
		{"both empty", nil, []av.CodecData{}, true},
		{"other sps", []av.CodecData{h264}, []av.CodecData{other}, false},
		{"track added", []av.CodecData{h264}, []av.CodecData{h264, aac}, false},
		{"order", []av.CodecData{h264, aac}, []av.CodecData{aac, h264}, false},
		{"nil track", []av.CodecData{nil}, []av.CodecData{h264}, false},
		{"nil tracks", []av.CodecData{nil}, []av.CodecData{nil}, true},
	} {
		if got := sameCodecs(tc.a, tc.b); got != tc.want {
			t.Errorf("%s: sameCodecs = %v, want %v", tc.name, got, tc.want)
		}
	}
}
