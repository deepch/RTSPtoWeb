package server

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/mp4"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

const frameTime = 40 * time.Millisecond // 25 fps

// liveSource is a camera that sends H.264 frames, a key frame every 10,
// until it is closed.
type liveSource struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
	once    sync.Once
	closed  chan struct{}
}

func (f *liveSource) Codecs() []av.CodecData     { return f.codecs }
func (f *liveSource) Packets() <-chan *av.Packet { return f.packets }
func (f *liveSource) Signals() <-chan int        { return f.signals }
func (f *liveSource) Close()                     { f.once.Do(func() { close(f.closed) }) }
func (f *liveSource) Bitrate() int64             { return 4000 }

func (f *liveSource) run() {
	for i := 0; ; i++ {
		key := i%10 == 0
		nal := []byte{0x41, 0x9a, byte(i)}
		if key {
			nal = []byte{0x65, 0x88, byte(i)}
		}
		pkt := &av.Packet{
			IsKeyFrame: key,
			Time:       time.Duration(i) * frameTime,
			Duration:   frameTime,
			Data:       append([]byte{0, 0, 0, byte(len(nal))}, nal...),
		}
		select {
		case f.packets <- pkt:
		case <-f.closed:
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// newMP4Env is newEnv with cameras that send frames and a save directory
// in a temporary directory.
func newMP4Env(t *testing.T, cfgJSON string) (*testEnv, string) {
	t.Helper()
	cfg, _, err := config.Parse([]byte(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	dial := func(rc relay.Config) (relay.Source, error) {
		if !strings.HasPrefix(rc.URL, "fake://") {
			return nil, errRefused
		}
		c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
		if err != nil {
			t.Error(err)
		}
		src := &liveSource{codecs: []av.CodecData{c}, packets: make(chan *av.Packet), signals: make(chan int), closed: make(chan struct{})}
		if strings.HasPrefix(rc.URL, "fake://silent") {
			return src, nil // codecs, but never a packet
		}
		go src.run()
		return src, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	reg := streams.New(ctx, streams.Options{Defaults: cfg.ChannelDefaults, Relay: relay.Options{
		Dial:          dial,
		RetryDelay:    10 * time.Millisecond,
		IdleTimeout:   time.Second,
		PacketTimeout: time.Second,
		CodecTimeout:  time.Second,
		Logf:          func(string, ...any) {},
	}})
	for id, s := range cfg.Streams {
		if err := reg.AddStream(id, s); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(t.TempDir(), "save")
	srv := New(reg, Options{Config: cfg, CodecTimeout: time.Second, SaveDir: dir})
	t.Cleanup(func() { cancel(); reg.Wait(); srv.Wait() })
	return &testEnv{t: t, reg: reg, srv: srv}, dir
}

// readMP4 demuxes the one file under dir/stream/channel.
func readMP4(t *testing.T, dir string) ([]av.CodecData, []av.Packet) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.mp4"))
	if err != nil || len(files) != 1 {
		t.Fatalf("files in %s: %v %v", dir, files, err)
	}
	return readMP4File(t, files[0])
}

// readMP4File demuxes one MP4 file.
func readMP4File(t *testing.T, name string) ([]av.CodecData, []av.Packet) {
	t.Helper()
	files := []string{name}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	// Without the index the demuxer does not return; fail instead.
	if !bytes.Contains(data, []byte("moov")) {
		t.Fatalf("%s has no moov index", files[0])
	}
	d := mp4.NewDemuxer(bytes.NewReader(data))
	codecs, err := d.Streams()
	if err != nil {
		t.Fatalf("%s: %v", files[0], err)
	}
	var pkts []av.Packet
	for {
		pkt, err := d.ReadPacket()
		if err != nil {
			break
		}
		pkts = append(pkts, pkt)
	}
	return codecs, pkts
}

func TestMP4Name(t *testing.T) {
	at := time.Date(2026, 12, 13, 15, 4, 5, 123456789, time.FixedZone("", 3*3600))
	if got, want := mp4Name(at), "2026-12-13T15-04-05.123456789+03-00.mp4"; got != want {
		t.Errorf("mp4Name = %q, want %q", got, want)
	}
	name := mp4Name(time.Now())
	if strings.ContainsAny(name, `:/\ `) || !filepath.IsLocal(name) {
		t.Errorf("unsafe name %q", name)
	}
	if mp4Name(at) == mp4Name(at.Add(time.Nanosecond)) {
		t.Error("two starts share a name")
	}
}

// TestSaveMP4 records one second from a camera: a valid MP4 that starts
// with a key frame at time 0 and holds 25 frames.
func TestSaveMP4(t *testing.T) {
	e, dir := newMP4Env(t, `{"streams": {"cam": {"channels": {"0": {"url": "fake://cam"}}}}}`)
	got := e.do("GET", "/stream/cam/channel/0/save/mp4/fragment/1s", "")
	if got.code != http.StatusOK || got.body != "await save started" {
		t.Fatalf("got %d %q", got.code, got.body)
	}
	e.srv.Wait()
	for p, want := range map[string]os.FileMode{
		filepath.Join(dir, "cam"):      os.ModeDir | 0o750,
		filepath.Join(dir, "cam", "0"): os.ModeDir | 0o750,
	} {
		if fi, err := os.Stat(p); err != nil || fi.Mode() != want {
			t.Errorf("%s: mode %v %v, want %v", p, fi.Mode(), err, want)
		}
	}
	files, _ := filepath.Glob(filepath.Join(dir, "cam", "0", "*.mp4"))
	for _, f := range files {
		if fi, err := os.Stat(f); err != nil || fi.Mode() != 0o640 {
			t.Errorf("%s: mode %v %v, want 0640", f, fi.Mode(), err)
		}
	}
	codecs, pkts := readMP4(t, filepath.Join(dir, "cam", "0"))
	if len(codecs) != 1 || codecs[0].Type() != av.H264 {
		t.Fatalf("codecs %v", codecs)
	}
	if len(pkts) != 25 {
		t.Fatalf("%d frames, want 25", len(pkts))
	}
	if !pkts[0].IsKeyFrame || pkts[0].Time != 0 {
		t.Errorf("first frame key %v time %v", pkts[0].IsKeyFrame, pkts[0].Time)
	}
	keys := 0
	for i, p := range pkts {
		if p.IsKeyFrame {
			keys++
		}
		if want := time.Duration(i) * frameTime; p.Time != want {
			t.Errorf("frame %d time %v, want %v", i, p.Time, want)
		}
	}
	if keys != 3 {
		t.Errorf("%d key frames, want 3", keys)
	}
}

// TestSaveMP4ChannelStops: deleting the channel ends a long recording and
// the file still gets its index.
func TestSaveMP4ChannelStops(t *testing.T) {
	e, dir := newMP4Env(t, `{"streams": {"cam": {"channels": {"0": {"url": "fake://cam"}}}}}`)
	if got := e.do("GET", "/stream/cam/channel/0/save/mp4/fragment/1h", ""); got.code != http.StatusOK {
		t.Fatalf("got %d %q", got.code, got.body)
	}
	eventually(t, "a viewer", func() bool {
		c, err := e.reg.Channel("cam", "0")
		return err == nil && c.Status().Viewers == 1
	})
	time.Sleep(100 * time.Millisecond) // a few frames
	if err := e.reg.DeleteChannel("cam", "0"); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { e.srv.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("recording did not stop with its channel")
	}
	if _, pkts := readMP4(t, filepath.Join(dir, "cam", "0")); len(pkts) == 0 || !pkts[0].IsKeyFrame {
		t.Errorf("%d frames", len(pkts))
	}
}

// TestSaveMP4Errors: unknown channels and bad durations are refused before
// anything is recorded.
func TestSaveMP4Errors(t *testing.T) {
	e, dir := newMP4Env(t, `{"streams": {"cam": {"channels": {"0": {"url": "fake://cam"}}}}}`)
	for path, code := range map[string]int{
		"/stream/nope/channel/0/save/mp4/fragment/1s":          http.StatusNotFound,
		"/stream/cam/channel/9/save/mp4/fragment/1s":           http.StatusNotFound,
		"/stream/cam/channel/0/save/mp4/fragment/10":           http.StatusBadRequest, // no unit
		"/stream/cam/channel/0/save/mp4/fragment/0s":           http.StatusBadRequest,
		"/stream/cam/channel/0/save/mp4/fragment/-1s":          http.StatusBadRequest,
		"/stream/cam/channel/0/save/mp4/fragment/later":        http.StatusBadRequest,
		"/stream/..%2F..%2Fetc/channel/0/save/mp4/fragment/1s": http.StatusNotFound,
	} {
		got := e.do("GET", path, "")
		if got.code != code {
			t.Errorf("%s: %d %s, want %d", path, got.code, got.body, code)
		}
		envelope(t, got)
	}
	e.srv.Wait()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("save directory created: %v", err)
	}
}

// TestSaveMP4Token: the route asks the token backend with proto "save".
func TestSaveMP4Token(t *testing.T) {
	b := newTokenBackend(t)
	e, _ := newMP4Env(t, `{"server": {"token": {"enable": true, "backend": "`+b.URL+`"}},
		"streams": {"cam": {"channels": {"0": {"url": "fake://cam"}}}}}`)
	b.set(`{"status":"0"}`, 0)
	if got := e.do("GET", "/stream/cam/channel/0/save/mp4/fragment/1s?token=x", ""); got.code != http.StatusForbidden {
		t.Errorf("refused: %d %s", got.code, got.body)
	}
	req, _, _ := b.last()
	if want := (tokenRequest{Proto: "save", Stream: "cam", Channel: "0", Token: "x", IP: "192.0.2.1"}); req != want {
		t.Errorf("backend got %+v, want %+v", req, want)
	}
	b.set(`{"status":"1"}`, 0)
	if got := e.do("GET", "/stream/cam/channel/0/save/mp4/fragment/1s?token=x", ""); got.code != http.StatusOK {
		t.Errorf("allowed: %d %s", got.code, got.body)
	}
}

// TestMP4TracksNil: a nil element of the codecs is a track without output
// instead of a panic.
func TestMP4TracksNil(t *testing.T) {
	h264, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	idx, keep := mp4Tracks([]av.CodecData{nil, h264, nil})
	if !slices.Equal(idx, []int8{-1, 0, -1}) || len(keep) != 1 || keep[0].Type() != av.H264 {
		t.Errorf("idx %v keep %v", idx, keep)
	}
}

// TestSaveMP4NothingRecorded: when the key frame never comes, the file
// with only a header is removed.
func TestSaveMP4NothingRecorded(t *testing.T) {
	e, dir := newMP4Env(t, `{"streams": {"cam": {"channels": {"0": {"url": "fake://silent"}}}}}`)
	c, err := e.reg.Channel("cam", "0")
	if err != nil {
		t.Fatal(err)
	}
	name, err := e.srv.recordMP4(c, time.Hour, 100*time.Millisecond, time.Now())
	if !errors.Is(err, errNothingRecorded) || name != "" {
		t.Fatalf("got %q %v, want %v", name, err, errNothingRecorded)
	}
	files, err := filepath.Glob(filepath.Join(dir, "cam", "0", "*"))
	if err != nil || len(files) != 0 {
		t.Errorf("files left: %v %v", files, err)
	}
}
