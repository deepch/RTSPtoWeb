package server

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/deepch/vdk/format/mp4"
)

func TestRecordMP4(t *testing.T) {
	// Thirty frames is 1.2s. The duration argument keeps 200ms: frames at
	// 0, 40, 80, 120 and 160 milliseconds.
	src := fakeVideo(t, 30, 30)
	path := filepath.Join(t.TempDir(), "clip.mp4")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := RecordMP4(f, src, 200*time.Millisecond); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Fatal("empty file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	mdat := bytes.Index(raw, []byte("mdat"))
	moov := bytes.Index(raw, []byte("moov"))
	if mdat < 0 || moov < 0 || moov < mdat {
		t.Fatalf("WriteTrailer did not append moov (mdat=%d moov=%d size=%d)", mdat, moov, len(raw))
	}

	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	d := mp4.NewDemuxer(in)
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
	if n != 5 {
		t.Fatalf("duration kept %d packets, want 5", n)
	}
	if src.n <= 5 {
		t.Fatalf("source was consumed (%d packets) without the duration bound", src.n)
	}
}
