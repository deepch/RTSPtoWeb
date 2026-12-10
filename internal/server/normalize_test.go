package server

import (
	"bytes"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
)

func TestNormalizeLiveKeepsForeignVideo(t *testing.T) {
	codecs := []av.CodecData{testCodec(t)}
	var last time.Duration
	var have bool
	data := []byte{1, 2, 3, 4}
	pkt := av.Packet{Idx: 4, IsKeyFrame: true, Data: data}
	out := NormalizeLive(codecs, pkt, &last, &have)
	if out.Idx != 0 || !bytes.Equal(out.Data, data) {
		t.Fatalf("retarget %+v", out)
	}
	out = NormalizeLive(codecs, pkt, &last, &have)
	if out.Time <= 0 || !bytes.Equal(out.Data, data) {
		t.Fatalf("stalled time %+v", out)
	}
}
