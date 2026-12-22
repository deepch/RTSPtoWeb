package push

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// Real SPS/PPS of a 640x480 baseline stream (vdk av/relay relay_test.go).
var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

func h264Codec(t *testing.T) av.CodecData {
	c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func aacCodec(t *testing.T) av.CodecData {
	c, err := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
		ObjectType: aacparser.AOT_AAC_LC, SampleRate: 48000, SampleRateIndex: 3,
		ChannelConfig: 1, ChannelLayout: av.CH_MONO,
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// camera is a source that sends 25 fps H.264 (a key frame every 10) and,
// with AAC, an audio frame per video frame, until relay closes it.
type camera struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	once    sync.Once
	closed  chan struct{}
}

func (c *camera) Codecs() []av.CodecData     { return c.codecs }
func (c *camera) Packets() <-chan *av.Packet { return c.packets }
func (c *camera) Signals() <-chan int        { return nil }
func (c *camera) Close()                     { c.once.Do(func() { close(c.closed) }) }

func (c *camera) run() {
	for i := 0; ; i++ {
		at := time.Duration(i) * 40 * time.Millisecond
		pkts := []*av.Packet{{IsKeyFrame: i%10 == 0, Time: at, Data: []byte{0, 0, 0, 2, 0x65, byte(i)}}}
		if len(c.codecs) > 1 {
			pkts = append(pkts, &av.Packet{Idx: 1, Time: at, Data: []byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c}})
		}
		for _, p := range pkts {
			select {
			case c.packets <- p:
			case <-c.closed:
				return
			}
		}
		select {
		case <-time.After(5 * time.Millisecond): // faster than real time
		case <-c.closed:
			return
		}
	}
}

// cameraDial dials a camera per URL: "rtsp://audio" also has AAC,
// "rtsp://audio-only" has no video.
func cameraDial(t *testing.T) func(relay.Config) (relay.Source, error) {
	return func(cfg relay.Config) (relay.Source, error) {
		var codecs []av.CodecData
		switch cfg.URL {
		case "rtsp://audio-only":
			codecs = []av.CodecData{aacCodec(t)}
		case "rtsp://audio":
			codecs = []av.CodecData{h264Codec(t), aacCodec(t)}
		default:
			codecs = []av.CodecData{h264Codec(t)}
		}
		c := &camera{codecs: codecs, packets: make(chan *av.Packet), closed: make(chan struct{})}
		if codecs[0].Type() == av.H264 {
			go c.run()
		}
		return c, nil
	}
}

// newRegistry runs the streams registry over fake cameras; out is its
// Output (Manager.Run) or nil.
func newRegistry(t *testing.T, out func(*streams.Channel)) (*streams.Registry, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	reg := streams.New(ctx, streams.Options{Output: out, Relay: relay.Options{
		Dial:          cameraDial(t),
		RetryDelay:    10 * time.Millisecond,
		PacketTimeout: time.Second,
		CodecTimeout:  time.Second,
		Logf:          func(string, ...any) {},
	}})
	t.Cleanup(func() { cancel(); reg.Wait() })
	return reg, cancel
}

func channel(t *testing.T, reg *streams.Registry, url string, push ...config.Push) *streams.Channel {
	t.Helper()
	if err := reg.AddStream("cam", config.Stream{Channels: map[string]config.Channel{"0": {URL: url, Push: push}}}); err != nil {
		t.Fatal(err)
	}
	c, err := reg.Channel("cam", "0")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// publisher is a fake RTMP server connection: it records what is
// published and fails a write after failAfter packets when that is set.
type publisher struct {
	url       string
	failAfter int

	mu      sync.Mutex
	header  []av.CodecData
	packets []av.Packet
	closed  bool
	tx      uint64
}

func (p *publisher) WriteHeader(c []av.CodecData) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("use of closed connection")
	}
	p.header = c
	return nil
}

func (p *publisher) WritePacket(pkt av.Packet) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errors.New("use of closed connection")
	}
	if p.failAfter > 0 && len(p.packets) >= p.failAfter {
		return fmt.Errorf("write tcp: broken pipe (%s)", p.url)
	}
	p.packets = append(p.packets, pkt)
	p.tx += uint64(len(pkt.Data))
	return nil
}

func (p *publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	return nil
}

func (p *publisher) TxBytes() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tx
}

func (p *publisher) snapshot() ([]av.CodecData, []av.Packet, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.header, append([]av.Packet(nil), p.packets...), p.closed
}

// server is a fake RTMP ingest: every dial is a new publisher.
type server struct {
	mu        sync.Mutex
	conns     []*publisher
	failAfter int // for the first connection only
}

func (s *server) dial(_ context.Context, url string) (Publisher, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := &publisher{url: url}
	if len(s.conns) == 0 {
		p.failAfter = s.failAfter
	}
	s.conns = append(s.conns, p)
	return p, nil
}

func (s *server) all() []*publisher {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]*publisher(nil), s.conns...)
}

func (s *server) byURL(url string) []*publisher {
	var out []*publisher
	for _, p := range s.all() {
		if p.url == url {
			out = append(out, p)
		}
	}
	return out
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// run starts a Pusher and stops it at the end of the test.
func run(t *testing.T, p *Pusher) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
}

func TestPublish(t *testing.T) {
	for _, tc := range []struct {
		name, camera, audio string
		tracks              []av.CodecType
		desc                string
	}{
		{"camera AAC", "rtsp://audio", AudioAuto, []av.CodecType{av.H264, av.AAC}, "AAC 48 kHz"},
		{"no camera audio, silent", "rtsp://video", AudioAuto, []av.CodecType{av.H264, av.AAC}, "silent AAC"},
		{"forced silence", "rtsp://audio", AudioSilent, []av.CodecType{av.H264, av.AAC}, "silent AAC"},
		{"video only", "rtsp://audio", AudioNone, []av.CodecType{av.H264}, ""},
		{"camera mode without audio", "rtsp://video", AudioCamera, []av.CodecType{av.H264}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, _ := newRegistry(t, nil)
			srv := &server{}
			p := New("cam/0", channel(t, reg, tc.camera), "rtmp://ingest/live/KEY", Options{Audio: tc.audio, Dial: srv.dial})
			run(t, p)
			eventually(t, "live", func() bool { return p.Status().State == StateLive })
			eventually(t, "packets", func() bool {
				_, pkts, _ := srv.all()[0].snapshot()
				return len(pkts) > 40
			})
			header, pkts, _ := srv.all()[0].snapshot()
			if len(header) != len(tc.tracks) {
				t.Fatalf("header %v, want %v", header, tc.tracks)
			}
			for i, c := range header {
				if c.Type() != tc.tracks[i] {
					t.Errorf("track %d: %v, want %v", i, c.Type(), tc.tracks[i])
				}
			}
			// Video starts at a key frame with time 0 (a silent frame for
			// time 0 may come first); nothing has a negative time.
			audio, video := 0, 0
			for _, pkt := range pkts {
				if pkt.Idx == 0 && video == 0 && (!pkt.IsKeyFrame || pkt.Time != 0) {
					t.Errorf("first video packet %+v", pkt)
				}
				if pkt.Idx == 0 {
					video++
				}
				if int(pkt.Idx) >= len(header) || pkt.Time < 0 {
					t.Fatalf("packet %+v", pkt)
				}
				if pkt.Idx == 1 {
					audio++
				}
			}
			if (len(header) == 2) != (audio > 0) {
				t.Errorf("%d audio packets with %d tracks", audio, len(header))
			}
			if st := p.Status(); st.Audio != tc.desc || !strings.HasPrefix(st.Video, "H.264 640×480") || st.Sessions != 1 {
				t.Errorf("status %+v", st)
			}
		})
	}
}

// After a broken connection the pusher connects again and is live once
// more, without a restart of the camera.
func TestReconnect(t *testing.T) {
	reg, _ := newRegistry(t, nil)
	srv := &server{failAfter: 20}
	var logs atomic.Int32
	p := New("cam/0", channel(t, reg, "rtsp://video"), "rtmp://ingest/live/KEY", Options{
		Dial: srv.dial, RetryMin: 10 * time.Millisecond, RetryMax: 50 * time.Millisecond,
		Logf: func(string, ...any) { logs.Add(1) },
	})
	run(t, p)
	eventually(t, "second session", func() bool { return len(srv.all()) >= 2 })
	eventually(t, "live again", func() bool {
		_, pkts, _ := srv.all()[1].snapshot()
		return p.Status().State == StateLive && len(pkts) > 10
	})
	if _, _, closed := srv.all()[0].snapshot(); !closed {
		t.Error("the broken connection was not closed")
	}
	st := p.Status()
	if st.Sessions < 2 || st.Error != "" {
		t.Errorf("status %+v", st)
	}
	if logs.Load() == 0 {
		t.Error("the error was not logged")
	}
}

type failingPublisher struct{}

func (failingPublisher) WriteHeader([]av.CodecData) error { return errors.New("publish denied") }
func (failingPublisher) WritePacket(av.Packet) error      { return nil }
func (failingPublisher) Close() error                     { return nil }
func (failingPublisher) TxBytes() uint64                  { return 0 }

// From RTSPtoRTMP: refused dials and refused publishing are retried, the
// error stays in the status.
func TestRetries(t *testing.T) {
	reg, _ := newRegistry(t, nil)
	var dials atomic.Int32
	p := New("cam/0", channel(t, reg, "rtsp://video"), "rtmp://x/live/k", Options{
		RetryMin: 10 * time.Millisecond, RetryMax: 20 * time.Millisecond,
		Dial: func(context.Context, string) (Publisher, error) {
			if dials.Add(1)%2 == 1 {
				return nil, errors.New("dial tcp: connection refused")
			}
			return failingPublisher{}, nil
		},
	})
	run(t, p)
	eventually(t, "4 dials", func() bool { return dials.Load() >= 4 })
	if st := p.Status(); st.State == StateLive || st.Error == "" || st.Sessions < 1 {
		t.Fatalf("status %+v", st)
	}
}

func TestNoVideo(t *testing.T) {
	if _, err := makePlan([]av.CodecData{aacCodec(t)}, AudioAuto); !errors.Is(err, ErrNoVideo) {
		t.Fatal(err)
	}
	reg, _ := newRegistry(t, nil)
	p := New("cam/0", channel(t, reg, "rtsp://audio-only"), "rtmp://x/live/k", Options{
		Dial: func(context.Context, string) (Publisher, error) {
			t.Error("dialed without video")
			return nil, errors.New("no")
		},
	})
	run(t, p)
	eventually(t, "error", func() bool { return p.Status().State == StateError })
	if !strings.Contains(p.Status().Error, "no H.264 or H.265") {
		t.Fatalf("status %+v", p.Status())
	}
}

func TestScrub(t *testing.T) {
	err := fmt.Errorf("publish rtmp://u:pw-1234@x/live/abcd-efgh rejected: %w", ErrCodecsChanged)
	got := scrub(err, "rtmp://u:pw-1234@x/live/abcd-efgh")
	if strings.Contains(got.Error(), "abcd-efgh") || strings.Contains(got.Error(), "pw-1234") || !errors.Is(got, ErrCodecsChanged) {
		t.Errorf("scrub: %v", got)
	}
	if e := errors.New("dial tcp: refused"); scrub(e, "rtmp://x/live/abcd-efgh") != e {
		t.Error("scrub changed a clean error")
	}
}

// The stream key never reaches the status (and so the API) when the
// server echoes it in an error.
func TestKeyNotInStatus(t *testing.T) {
	reg, _ := newRegistry(t, nil)
	srv := &server{failAfter: 5}
	p := New("cam/0", channel(t, reg, "rtsp://video"), "rtmp://ingest/live/secret-key", Options{Dial: srv.dial, RetryMin: time.Hour})
	run(t, p)
	eventually(t, "error", func() bool { return p.Status().State == StateError })
	if st := p.Status(); strings.Contains(st.Error, "secret-key") || !strings.Contains(st.Error, "broken pipe") {
		t.Fatalf("status %+v", st)
	}
}

// The manager runs the targets of config.json with their channel, keeps
// the unchanged ones running when the targets change, and stops them when
// the channel is deleted or the registry shuts down.
func TestManagerLifecycle(t *testing.T) {
	srv := &server{}
	m := NewManager(Options{Dial: srv.dial, RetryMin: 10 * time.Millisecond})
	reg, cancel := newRegistry(t, m.Run)
	a := config.Push{URL: "rtmp://a/live/KEY-A"}
	b := config.Push{URL: "rtmp://b/live/KEY-B", Audio: AudioNone}
	channel(t, reg, "rtsp://video", a)

	live := func(n int) func() bool {
		return func() bool {
			ts := m.Targets("cam", "0")
			if len(ts) != n {
				return false
			}
			for _, tg := range ts {
				if tg.Status.State != StateLive {
					return false
				}
			}
			return true
		}
	}
	eventually(t, "target a live", live(1))

	if err := reg.SetPush("cam", "0", []config.Push{a, b}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "targets a and b live", live(2))
	if n := len(srv.byURL(a.URL)); n != 1 {
		t.Errorf("target a dialed %d times, it should have kept running", n)
	}
	if ts := m.Targets("cam", "0"); ts[1].Config != b || ts[1].Status.Audio != "" {
		t.Errorf("targets %+v", ts)
	}
	if st, _ := reg.Stream("cam"); len(st.Channels["0"].Push) != 2 {
		t.Errorf("registry config %+v", st)
	}

	// Removing a closes its connection.
	if err := reg.SetPush("cam", "0", []config.Push{b}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a closed", func() bool { _, _, closed := srv.byURL(a.URL)[0].snapshot(); return closed })
	eventually(t, "b alone", live(1))

	// Editing the channel restarts its pushes; deleting it stops them.
	if err := reg.EditChannel("cam", "0", config.Channel{URL: "rtsp://audio", Push: []config.Push{b}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "b reconnected", func() bool { return len(srv.byURL(b.URL)) == 2 && live(1)() })
	if _, _, closed := srv.byURL(b.URL)[0].snapshot(); !closed {
		t.Error("the push of the old channel is still open")
	}
	if err := reg.DeleteChannel("cam", "0"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "b closed", func() bool { _, _, closed := srv.byURL(b.URL)[1].snapshot(); return closed })
	if ts := m.Targets("cam", "0"); ts != nil {
		t.Errorf("targets of a deleted channel: %+v", ts)
	}

	// Shutdown: cancelling the registry ends every push, and Wait waits
	// for them.
	if err := reg.AddChannel("cam", "1", config.Channel{URL: "rtsp://video", Push: []config.Push{a}}); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a live on channel 1", func() bool {
		ts := m.Targets("cam", "1")
		return len(ts) == 1 && ts[0].Status.State == StateLive
	})
	cancel()
	waited := make(chan struct{})
	go func() { reg.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("registry Wait did not return: a push is still running")
	}
	for _, p := range srv.all() {
		if _, _, closed := p.snapshot(); !closed {
			t.Errorf("connection to %s still open after shutdown", p.url)
		}
	}
	if ts := m.Targets("cam", "1"); ts != nil {
		t.Errorf("targets after shutdown: %+v", ts)
	}
}
