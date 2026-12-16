package server

import (
	"bytes"
	"io"
	"strings"
	"testing"

	"github.com/deepch/vdk/format/ts"
)

func TestHLSTSPlaylistAndSegment(t *testing.T) {
	// Two groups of pictures: a key frame plus two deltas, then a key frame.
	// The first segment closes on the second key frame.
	src := fakeVideo(t, 4, 3)
	cut, err := CutHLSTS(src)
	if err != nil {
		t.Fatal(err)
	}
	pl := cut.Playlist()
	for _, want := range []string{"segment/0/file.ts", "segment/1/file.ts"} {
		if !strings.Contains(pl, want) {
			t.Fatalf("playlist missing %s:\n%s", want, pl)
		}
	}

	seg, ok := cut.Segment(0)
	if !ok {
		t.Fatal("missing segment 0")
	}
	if len(seg) == 0 || len(seg)%188 != 0 {
		t.Fatalf("segment size %d", len(seg))
	}
	for off := 0; off < len(seg); off += 188 {
		if seg[off] != 0x47 {
			t.Fatalf("TS sync byte at %d is %#x", off, seg[off])
		}
	}

	d := ts.NewDemuxer(bytes.NewReader(seg))
	if _, err := d.Streams(); err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		if _, err := d.ReadPacket(); err != nil {
			if err == io.EOF {
				break
			}
			t.Fatal(err)
		}
		n++
	}
	if n != 3 {
		t.Fatalf("segment 0 has %d packets, want the 3 packets before the next key frame", n)
	}
}
