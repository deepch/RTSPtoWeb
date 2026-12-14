package server

import (
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
)

// mp4Viewer stands for a relay.Viewer: packets the test sends and codecs
// with a generation the test changes.
type mp4Viewer struct {
	ch     chan av.Packet
	mu     sync.Mutex
	codecs []av.CodecData
	gen    uint64
}

func (v *mp4Viewer) Packets() <-chan av.Packet { return v.ch }

func (v *mp4Viewer) Codecs() ([]av.CodecData, uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.codecs, v.gen
}

// reconnect sets new codecs and a new generation, as relay does when the
// camera reconnects.
func (v *mp4Viewer) reconnect(codecs []av.CodecData) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.codecs, v.gen = codecs, v.gen+1
}

func h264Codec(t *testing.T) av.CodecData {
	t.Helper()
	c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func aacCodec(t *testing.T) av.CodecData {
	t.Helper()
	c, err := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRate: 48000, ChannelLayout: av.CH_MONO,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func videoPkt(idx int8, i int, key bool) av.Packet {
	nal := []byte{0x41, 0x9a, byte(i)}
	if key {
		nal = []byte{0x65, 0x88, byte(i)}
	}
	return av.Packet{Idx: idx, IsKeyFrame: key, Time: time.Duration(i) * frameTime, Duration: frameTime,
		Data: append([]byte{0, 0, 0, byte(len(nal))}, nal...)}
}

func audioPkt(idx int8, at time.Duration, key bool) av.Packet {
	return av.Packet{Idx: idx, IsKeyFrame: key, Time: at, Duration: 20 * time.Millisecond, Data: []byte{0x21, 0x10, 0x04}}
}

// record runs writeMP4 over v in the background into a new file and
// returns the file name and a channel with its result.
func record(t *testing.T, v *mp4Viewer, done <-chan struct{}, dur, noVideo time.Duration) (string, <-chan error) {
	t.Helper()
	name := filepath.Join(t.TempDir(), "out.mp4")
	f, err := os.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	codecs, gen := v.Codecs()
	idx := make([]int8, len(codecs))
	var keep []av.CodecData
	for i, cd := range codecs {
		idx[i] = -1
		if cd != nil {
			idx[i] = int8(len(keep))
			keep = append(keep, cd)
		}
	}
	errc := make(chan error, 1)
	go func() {
		_, err := writeMP4(f, v, done, codecs, keep, gen, idx, dur, noVideo, nil)
		f.Close()
		errc <- err
	}()
	return name, errc
}

func waitResult(t *testing.T, errc <-chan error, within time.Duration) {
	t.Helper()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(within):
		t.Fatal("the recording did not end")
	}
}

// TestSaveMP4NoVideo: a recording ends after noVideo without a video
// packet and still gets its index; video packets keep it going.
func TestSaveMP4NoVideo(t *testing.T) {
	v := &mp4Viewer{ch: make(chan av.Packet), codecs: []av.CodecData{h264Codec(t), aacCodec(t)}}
	const noVideo = 150 * time.Millisecond
	name, errc := record(t, v, nil, time.Hour, noVideo)
	// 300 ms of video, longer than noVideo: the timer is reset by video.
	start := time.Now()
	var stop time.Time // the last video packet was taken before this
	for i := 0; time.Since(start) < 2*noVideo; i++ {
		v.ch <- videoPkt(0, i, i%10 == 0)
		stop = time.Now()
		time.Sleep(10 * time.Millisecond)
	}
	// Then audio only: it does not count as video.
	audio := time.NewTicker(20 * time.Millisecond)
	defer audio.Stop()
	for ended := false; !ended; {
		select {
		case v.ch <- audioPkt(1, time.Second, false):
			<-audio.C
		case err := <-errc:
			if err != nil {
				t.Fatal(err)
			}
			ended = true
		case <-time.After(3 * time.Second):
			t.Fatal("the recording did not end without video")
		}
	}
	if d := time.Since(stop); d < noVideo-5*time.Millisecond {
		t.Errorf("ended %v after the last video packet, want >= %v", d, noVideo)
	}
	if _, pkts := readMP4File(t, name); len(pkts) == 0 || !pkts[0].IsKeyFrame {
		t.Errorf("%d packets", len(pkts))
	}
}

// TestSaveMP4StartsOnVideoKey: an audio packet marked as a key frame does
// not start the recording; the first packet in the file is the video key
// frame at time 0.
func TestSaveMP4StartsOnVideoKey(t *testing.T) {
	v := &mp4Viewer{ch: make(chan av.Packet), codecs: []av.CodecData{h264Codec(t), aacCodec(t)}}
	done := make(chan struct{})
	name, errc := record(t, v, done, time.Hour, time.Hour)
	v.ch <- audioPkt(1, 0, true)
	v.ch <- videoPkt(0, 0, false) // not a key frame: skipped
	v.ch <- videoPkt(0, 1, true)
	v.ch <- audioPkt(1, frameTime, true)
	v.ch <- videoPkt(0, 2, false)
	v.ch <- audioPkt(1, 2*frameTime, false)
	close(done)
	waitResult(t, errc, 3*time.Second)
	codecs, pkts := readMP4File(t, name)
	if len(codecs) != 2 {
		t.Fatalf("codecs %v", codecs)
	}
	if len(pkts) == 0 {
		t.Fatal("no packets")
	}
	first := pkts[0]
	if !codecs[first.Idx].Type().IsVideo() || !first.IsKeyFrame || first.Time != 0 {
		t.Errorf("first packet: track %d key %v time %v", first.Idx, first.IsKeyFrame, first.Time)
	}
	var video, audio int
	for _, p := range pkts {
		if codecs[p.Idx].Type().IsVideo() {
			video++
		} else {
			audio++
		}
	}
	if video != 2 || audio != 2 {
		t.Errorf("video %d audio %d, want 2 and 2", video, audio)
	}
}

// TestSaveMP4Reconnect: a reconnect with the same SPS/PPS keeps the
// recording; other codecs end it.
func TestSaveMP4Reconnect(t *testing.T) {
	v := &mp4Viewer{ch: make(chan av.Packet), codecs: []av.CodecData{h264Codec(t)}}
	name, errc := record(t, v, nil, time.Hour, time.Hour)
	for i := range 5 {
		v.ch <- videoPkt(0, i, i == 0)
	}
	v.reconnect([]av.CodecData{h264Codec(t)})
	for i := 5; i < 10; i++ {
		v.ch <- videoPkt(0, i, i == 5)
	}
	select {
	case err := <-errc:
		t.Fatalf("the recording ended on a reconnect with the same codecs: %v", err)
	default:
	}
	v.reconnect([]av.CodecData{aacCodec(t)})
	// The recording may already have seen the new codecs with frame 9.
	select {
	case v.ch <- audioPkt(0, 10*frameTime, false):
		waitResult(t, errc, 3*time.Second)
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the recording did not end on other codecs")
	}
	// Frame 9 is dropped when the codecs changed before it was handled.
	if _, pkts := readMP4File(t, name); len(pkts) != 9 && len(pkts) != 10 {
		t.Errorf("%d frames, want 10 (or 9)", len(pkts))
	}
}

// TestSaveMP4NilCodec: a nil element of the codecs is a track without
// output; its packets are skipped instead of panicking.
func TestSaveMP4NilCodec(t *testing.T) {
	v := &mp4Viewer{ch: make(chan av.Packet), codecs: []av.CodecData{nil, h264Codec(t)}}
	done := make(chan struct{})
	name, errc := record(t, v, done, time.Hour, time.Hour)
	v.ch <- videoPkt(0, 0, true) // the nil track
	for i := range 3 {
		v.ch <- videoPkt(1, i, i == 0)
	}
	v.ch <- videoPkt(0, 3, false)
	close(done)
	waitResult(t, errc, 3*time.Second)
	codecs, pkts := readMP4File(t, name)
	if len(codecs) != 1 || codecs[0].Type() != av.H264 {
		t.Fatalf("codecs %v", codecs)
	}
	if len(pkts) != 3 {
		t.Errorf("%d frames, want 3", len(pkts))
	}
}

// TestSaveMP4BadIndex: packets with an index outside the tracks, negative
// or too large, are dropped instead of panicking.
func TestSaveMP4BadIndex(t *testing.T) {
	v := &mp4Viewer{ch: make(chan av.Packet), codecs: []av.CodecData{h264Codec(t)}}
	done := make(chan struct{})
	name, errc := record(t, v, done, time.Hour, time.Hour)
	v.ch <- videoPkt(-1, 0, true)
	v.ch <- videoPkt(1, 0, true)
	for i := range 3 {
		v.ch <- videoPkt(0, i, i == 0)
	}
	v.ch <- videoPkt(-128, 3, false)
	close(done)
	waitResult(t, errc, 3*time.Second)
	if _, pkts := readMP4File(t, name); len(pkts) != 3 {
		t.Errorf("%d frames, want 3", len(pkts))
	}
}

// running is the number of recordings the server counts.
func (s *Server) running() int {
	s.rec.mu.Lock()
	defer s.rec.mu.Unlock()
	return s.rec.total
}

// TestSaveMP4Limits: save_max_duration, save_max_per_channel and
// save_max_total refuse a request before anything starts, and a finished
// recording frees its slot.
func TestSaveMP4Limits(t *testing.T) {
	e, _ := newMP4Env(t, `{"server": {"save_max_duration": "1m", "save_max_per_channel": 1, "save_max_total": 2},
		"streams": {"cam": {"channels": {"0": {"url": "fake://cam"}, "1": {"url": "fake://cam1"}, "2": {"url": "fake://cam2"}}}}}`)
	refused := func(path string, code int) {
		t.Helper()
		got := e.do("GET", path, "")
		if got.code != code {
			t.Fatalf("%s: %d %s, want %d", path, got.code, got.body, code)
		}
		if _, payload := envelope(t, got); code == http.StatusTooManyRequests && payload != ErrTooManyRecordings.Error() {
			t.Errorf("%s: payload %v", path, payload)
		}
	}
	started := func(path string) {
		t.Helper()
		if got := e.do("GET", path, ""); got.code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, got.code, got.body)
		}
	}

	refused("/stream/cam/channel/0/save/mp4/fragment/2m", http.StatusBadRequest)
	started("/stream/cam/channel/0/save/mp4/fragment/1m")
	refused("/stream/cam/channel/0/save/mp4/fragment/1s", http.StatusTooManyRequests) // per channel
	started("/stream/cam/channel/1/save/mp4/fragment/500ms")
	refused("/stream/cam/channel/2/save/mp4/fragment/1s", http.StatusTooManyRequests) // total
	if n := e.srv.running(); n != 2 {
		t.Errorf("%d recordings counted, want 2", n)
	}

	// The 500 ms recording ends and frees its slot.
	eventually(t, "a slot", func() bool { return e.srv.running() == 1 })
	started("/stream/cam/channel/2/save/mp4/fragment/500ms")
	eventually(t, "the slot again", func() bool { return e.srv.running() == 1 })

	// Stopping the channel ends the long one; then nothing is counted.
	if err := e.reg.DeleteChannel("cam", "0"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "no recordings", func() bool { return e.srv.running() == 0 })
}

// TestSaveMP4AfterWait: once Wait has begun, new recordings are refused.
func TestSaveMP4AfterWait(t *testing.T) {
	e, _ := newMP4Env(t, `{"streams": {"cam": {"channels": {"0": {"url": "fake://cam"}}}}}`)
	e.srv.Wait()
	got := e.do("GET", "/stream/cam/channel/0/save/mp4/fragment/1s", "")
	if got.code != http.StatusServiceUnavailable {
		t.Fatalf("got %d %s", got.code, got.body)
	}
	envelope(t, got)
	if n := e.srv.running(); n != 0 {
		t.Errorf("%d recordings counted", n)
	}
}
