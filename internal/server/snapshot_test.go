package server

import (
	"bytes"
	"testing"
)

func TestSnapshotFrame(t *testing.T) {
	c := h264CodecLevel(t, 30)
	for _, bad := range [][]byte{nil, {0, 0, 0, 2, 1}, {0, 0, 0, 0, 1}, {255, 255, 255, 255, 1}} {
		if _, data := snapshotFrame(c, bad); data != nil {
			t.Fatal("accepted invalid sample")
		}
	}
	format, data := snapshotFrame(c, []byte{0, 0, 0, 2, 101, 2})
	if format != "h264" || !bytes.HasSuffix(data, []byte{0, 0, 0, 1, 101, 2}) || !bytes.Contains(data, testSPS[:3]) {
		t.Fatal("invalid Annex B")
	}
}
func TestSnapshotOptIn(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	for _, path := range []string{"", "ffmpeg"} {
		t.Setenv("RTSPTOWEB_SNAPSHOT_FFMPEG", path)
		if got := e.do("GET", "/stream/cam/channel/0/snapshot.jpg", ""); got.code != 404 {
			t.Fatal(got)
		}
	}
}
