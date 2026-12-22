package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
)

// manyTracks is a camera announcing n tracks: codec(i) for each index.
func manyTracks(n int, codec func(i int) av.CodecData) []av.CodecData {
	out := make([]av.CodecData, n)
	for i := range out {
		out[i] = codec(i)
	}
	return out
}

// TestTrackLimitMP4: 200 tracks give at most maxTracks MP4 tracks, every
// index fits int8 and points into the output.
func TestTrackLimitMP4(t *testing.T) {
	v, a := h264Codec(t), aacCodec(t)
	codecs := manyTracks(200, func(i int) av.CodecData {
		if i%2 == 0 {
			return v
		}
		return a
	})
	idx, keep := mp4Tracks(codecs)
	if len(idx) > maxTracks || len(keep) > maxTracks || len(keep) == 0 {
		t.Fatalf("idx %d, keep %d, want at most %d", len(idx), len(keep), maxTracks)
	}
	for i, n := range idx {
		if n < -1 || int(n) >= len(keep) {
			t.Errorf("idx[%d] = %d", i, n)
		}
	}
}

// TestTrackLimitMSE: 200 tracks, the playable audio only past maxTracks:
// it is not picked, and no index is past the limit.
func TestTrackLimitMSE(t *testing.T) {
	v, a := h264Codec(t), aacCodec(t)
	codecs := manyTracks(200, func(i int) av.CodecData {
		switch {
		case i == 0:
			return v
		case i >= maxTracks:
			return a
		}
		return nil
	})
	keep, out, mime := mseTracks(codecs)
	if len(keep) != 1 || keep[0] != 0 || len(out) != 1 || strings.Contains(mime, "mp4a") {
		t.Errorf("keep %v, mime %q: a track past the limit was picked", keep, mime)
	}
	keep, _, _ = mseTracks(manyTracks(200, func(int) av.CodecData { return v }))
	if len(keep) > maxTracks {
		t.Errorf("%d tracks", len(keep))
	}
	for _, i := range keep {
		if i >= maxTracks {
			t.Errorf("track %d kept", i)
		}
	}
}

// TestTrackLimitMP4Packets: a recording over a 200-track camera writes the
// video of track 0 and drops packets with Idx >= maxTracks or a wrapped
// negative Idx, without a panic.
func TestTrackLimitMP4Packets(t *testing.T) {
	v, a := h264Codec(t), aacCodec(t)
	codecs := manyTracks(200, func(i int) av.CodecData {
		if i == 0 {
			return v
		}
		return a
	})
	idx, keep := mp4Tracks(codecs)
	view := &mp4Viewer{ch: make(chan av.Packet), codecs: codecs}
	done := make(chan struct{})
	name := t.TempDir() + "/out.mp4"
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	errc := make(chan error, 1)
	go func() {
		_, err := writeMP4(f, view, done, limitTracks(codecs), keep, 0, idx, time.Hour, time.Hour, nil)
		f.Close()
		errc <- err
	}()
	for i := range 3 {
		view.ch <- videoPkt(0, i, i == 0)
		view.ch <- videoPkt(maxTracks, i, true)
		view.ch <- videoPkt(127, i, true)
		view.ch <- videoPkt(-56, i, true) // 200 wrapped to int8
	}
	close(done)
	waitResult(t, errc, 3*time.Second)
	if _, pkts := readMP4File(t, name); len(pkts) != 3 {
		t.Errorf("%d frames, want 3", len(pkts))
	}
}

// TestTrackLimitMSEPackets: mseServe over 200 tracks sends what it sends
// for the camera with only its first tracks; packets of tracks past the
// limit are dropped.
func TestTrackLimitMSEPackets(t *testing.T) {
	f := mseLoadFixture(t, false)
	want, _ := mseServeAll(t, mseFixture{codecs: f.codecs[:1]}, onlyTrack(f.packets, 0))

	// video at 0, AAC only past the limit: it must not be picked
	codecs := manyTracks(200, func(i int) av.CodecData {
		switch {
		case i == 0:
			return f.codecs[0]
		case i >= maxTracks:
			return f.codecs[1]
		}
		return nil
	})
	var pkts []av.Packet
	for _, p := range f.packets {
		if p.Idx == 1 {
			for _, idx := range []int8{maxTracks, 127, -56} {
				p.Idx = idx
				pkts = append(pkts, p)
			}
			continue
		}
		pkts = append(pkts, p)
	}
	got, err := mseServeAll(t, mseFixture{codecs: codecs}, pkts)
	if !errors.Is(err, errMSENoVideo) {
		t.Fatalf("mseServe = %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("%d messages, want %d", len(got), len(want))
	}
	for i := range got {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("message %d differs from the camera with one track", i)
		}
	}
}

func onlyTrack(pkts []av.Packet, idx int8) []av.Packet {
	var out []av.Packet
	for _, p := range pkts {
		if p.Idx == idx {
			out = append(out, p)
		}
	}
	return out
}

// TestTrackLimitWebRTC: Forward over 200 tracks hands only the first
// maxTracks to UpdateCodec and drops packets past the limit.
func TestTrackLimitWebRTC(t *testing.T) {
	v := h264(t)
	codecs := manyTracks(200, func(int) av.CodecData { return v })
	m := &muxer{}
	view := &codecFakeViewer{fakeViewer: newViewer()}
	view.set(codecs...)
	errc := make(chan error, 1)
	go func() { errc <- Forward(context.Background(), m, view, codecs, 100*time.Millisecond) }()
	view.ch <- av.Packet{Idx: 0, Data: []byte{1}}
	eventually(t, "first packet", func() bool { n, _ := m.state(); return n == 1 })
	view.set(manyTracks(200, func(int) av.CodecData { return h264(t) })...) // new SPS/PPS
	view.ch <- av.Packet{Idx: maxTracks, Data: []byte{2}}
	view.ch <- av.Packet{Idx: -56, Data: []byte{3}}
	view.ch <- av.Packet{Idx: 15, Data: []byte{4}}
	if err := <-errc; !errors.Is(err, relay.ErrNoPackets) {
		t.Fatalf("err = %v", err)
	}
	if n, _ := m.state(); n != 2 {
		t.Errorf("%d packets written, want 2", n)
	}
	if len(m.updates) != maxTracks {
		t.Errorf("%d codec updates, want %d", len(m.updates), maxTracks)
	}
}

// TestTrackLimitLogsOnce: one log line per channel, not per viewer.
func TestTrackLimitLogsOnce(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)

	e := newEnv(t, `{"streams": {"tl": {"channels": {"0": {"url": "rtsp://h/x", "on_demand": true}, "1": {"url": "rtsp://h/y", "on_demand": true}}}}}`)
	v := h264(t)
	codecs := manyTracks(200, func(int) av.CodecData { return v })
	for _, id := range []string{"0", "1", "0", "1", "0"} {
		ch, err := e.reg.Channel("tl", id)
		if err != nil {
			t.Fatal(err)
		}
		if got := limitChannelTracks(ch, codecs); len(got) != maxTracks {
			t.Fatalf("%d tracks", len(got))
		}
	}
	if n := strings.Count(buf.String(), "too many tracks"); n != 2 {
		t.Errorf("%d log lines, want 2:\n%s", n, buf.String())
	}
}
