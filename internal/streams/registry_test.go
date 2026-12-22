package streams

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/h264parser"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// Real SPS/PPS of a 640x480 baseline stream (vdk av/relay relay_test.go).
var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

// fakeSource is a connected camera: codecs from the start, packets on
// demand, closed when relay closes the session.
type fakeSource struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
	once    sync.Once
	closed  chan struct{}
	bitrate int64
}

func (f *fakeSource) Codecs() []av.CodecData     { return f.codecs }
func (f *fakeSource) Packets() <-chan *av.Packet { return f.packets }
func (f *fakeSource) Signals() <-chan int        { return f.signals }
func (f *fakeSource) Close()                     { f.once.Do(func() { close(f.closed) }) }
func (f *fakeSource) Bitrate() int64             { return f.bitrate }

// fakeDial dials by URL: "fail://..." returns an error, anything else a
// fakeSource. It remembers the live source of every URL.
type fakeDial struct {
	t       *testing.T
	mu      sync.Mutex
	dials   map[string]int
	sources map[string]*fakeSource
	down    map[string]bool // dial fails while set
}

func newFakeDial(t *testing.T) *fakeDial {
	return &fakeDial{t: t, dials: map[string]int{}, sources: map[string]*fakeSource{}, down: map[string]bool{}}
}

var errRefused = errors.New("connection refused")

func (d *fakeDial) dial(cfg relay.Config) (relay.Source, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dials[cfg.URL]++
	if strings.HasPrefix(cfg.URL, "fail://") || d.down[cfg.URL] {
		return nil, errRefused
	}
	c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		d.t.Error(err)
	}
	src := &fakeSource{codecs: []av.CodecData{c}, packets: make(chan *av.Packet, 16), signals: make(chan int, 1), closed: make(chan struct{}), bitrate: 4000}
	d.sources[cfg.URL] = src
	return src, nil
}

func (d *fakeDial) setDown(url string, down bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.down[url] = down
}

func (d *fakeDial) count(url string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.dials[url]
}

func (d *fakeDial) source(url string) *fakeSource {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sources[url]
}

func testRegistry(t *testing.T, d *fakeDial) *Registry {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	r := New(ctx, Options{Relay: relay.Options{
		Dial:          d.dial,
		RetryDelay:    10 * time.Millisecond,
		IdleTimeout:   80 * time.Millisecond,
		PacketTimeout: time.Second,
		CodecTimeout:  time.Second,
		Logf:          func(string, ...any) {},
	}})
	t.Cleanup(func() { cancel(); r.Wait() })
	return r
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func cam(urls ...string) config.Stream {
	s := config.Stream{Name: "cam", Channels: map[string]config.Channel{}}
	for i, u := range urls {
		s.Channels[string(rune('0'+i))] = config.Channel{URL: u}
	}
	return s
}

func mustChannel(t *testing.T, r *Registry, s, c string) *Channel {
	t.Helper()
	ch, err := r.Channel(s, c)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestCRUD(t *testing.T) {
	d := newFakeDial(t)
	r := testRegistry(t, d)

	if err := r.AddStream("a", cam("rtsp://a0", "rtsp://a1")); err != nil {
		t.Fatal(err)
	}
	if err := r.AddStream("a", cam("rtsp://x")); !errors.Is(err, ErrStreamExists) {
		t.Errorf("duplicate AddStream = %v", err)
	}
	if ids, err := r.Channels("a"); err != nil || !slices.Equal(ids, []string{"0", "1"}) {
		t.Errorf("Channels = %v, %v", ids, err)
	}
	if err := r.AddChannel("a", "2", config.Channel{URL: "rtsp://a2"}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddChannel("a", "2", config.Channel{URL: "rtsp://a2"}); !errors.Is(err, ErrChannelExists) {
		t.Errorf("duplicate AddChannel = %v", err)
	}
	if err := r.AddChannel("nope", "0", config.Channel{URL: "rtsp://x"}); !errors.Is(err, ErrStreamNotFound) {
		t.Errorf("AddChannel to missing stream = %v", err)
	}
	if s, ok := r.Stream("a"); !ok || len(s.Channels) != 3 || s.Channels["2"].URL != "rtsp://a2" {
		t.Errorf("Stream = %+v, %v", s, ok)
	}

	old := mustChannel(t, r, "a", "1")
	if err := r.EditChannel("a", "1", config.Channel{URL: "rtsp://a1b"}); err != nil {
		t.Fatal(err)
	}
	if !closed(old.Done()) {
		t.Error("edited channel still running")
	}
	if got := mustChannel(t, r, "a", "1").Config().URL; got != "rtsp://a1b" {
		t.Errorf("edited url = %q", got)
	}
	eventually(t, "edited channel dials", func() bool { return d.count("rtsp://a1b") > 0 })

	c2 := mustChannel(t, r, "a", "2")
	if err := r.DeleteChannel("a", "2"); err != nil {
		t.Fatal(err)
	}
	if !closed(c2.Done()) {
		t.Error("deleted channel still running")
	}
	if _, err := r.Channel("a", "2"); !errors.Is(err, ErrChannelNotFound) {
		t.Errorf("deleted channel = %v", err)
	}
	if _, err := c2.Subscribe(); !errors.Is(err, ErrStopped) {
		t.Errorf("Subscribe on deleted channel = %v", err)
	}
	if err := r.DeleteChannel("a", "2"); !errors.Is(err, ErrChannelNotFound) {
		t.Errorf("second DeleteChannel = %v", err)
	}
	if err := r.EditChannel("a", "9", config.Channel{}); !errors.Is(err, ErrChannelNotFound) {
		t.Errorf("EditChannel missing = %v", err)
	}

	c0 := mustChannel(t, r, "a", "0")
	if err := r.DeleteStream("a"); err != nil {
		t.Fatal(err)
	}
	if !closed(c0.Done()) {
		t.Error("channel of deleted stream still running")
	}
	if _, ok := r.Stream("a"); ok || len(r.Streams()) != 0 {
		t.Error("stream not deleted")
	}
	for _, err := range []error{r.DeleteStream("a"), r.EditStream("a", cam())} {
		if !errors.Is(err, ErrStreamNotFound) {
			t.Errorf("missing stream: %v", err)
		}
	}
}

// Streams returns copies: changing them does not change the registry.
func TestStreamsCopy(t *testing.T) {
	r := testRegistry(t, newFakeDial(t))
	in := cam("rtsp://a0")
	r.AddStream("a", in)
	in.Channels["0"] = config.Channel{URL: "changed"}
	all := r.Streams()
	all["a"].Channels["0"] = config.Channel{URL: "changed"}
	if s, _ := r.Stream("a"); s.Channels["0"].URL != "rtsp://a0" {
		t.Errorf("registry config changed: %+v", s)
	}
}

func TestStopOneChannelKeepsOthers(t *testing.T) {
	d := newFakeDial(t)
	r := testRegistry(t, d)
	r.AddStream("a", cam("rtsp://a0", "rtsp://a1"))
	r.AddStream("b", cam("rtsp://b0"))

	b0 := mustChannel(t, r, "b", "0")
	a1 := mustChannel(t, r, "a", "1")
	v, err := b0.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	eventually(t, "all running", func() bool {
		return d.source("rtsp://a0") != nil && d.source("rtsp://a1") != nil && d.source("rtsp://b0") != nil
	})

	if err := r.DeleteChannel("a", "0"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a/0 source closed", func() bool { return closed(d.source("rtsp://a0").closed) })
	if err := r.DeleteStream("a"); err != nil {
		t.Fatal(err)
	}
	if !closed(a1.Done()) {
		t.Error("a/1 still running")
	}

	// b/0 is untouched: same session, still delivering to its viewer.
	if closed(b0.Done()) || closed(d.source("rtsp://b0").closed) || d.count("rtsp://b0") != 1 {
		t.Fatal("b/0 was stopped")
	}
	d.source("rtsp://b0").packets <- &av.Packet{IsKeyFrame: true, Data: []byte{0, 0, 0, 1, 0x65}}
	select {
	case <-v.Packets():
	case <-time.After(time.Second):
		t.Fatal("b/0 viewer got no packet")
	}
}

func TestOnDemandStartStop(t *testing.T) {
	d := newFakeDial(t)
	r := testRegistry(t, d)
	r.AddStream("a", config.Stream{Channels: map[string]config.Channel{"0": {URL: "rtsp://od", OnDemand: true}}})
	c := mustChannel(t, r, "a", "0")

	time.Sleep(50 * time.Millisecond)
	if d.count("rtsp://od") != 0 || c.Status().Running {
		t.Fatal("on_demand channel connected without viewers")
	}
	// Status does not wake the camera.
	if st := c.Status(); !st.OnDemand || st.Running || len(st.Codecs) != 0 {
		t.Errorf("idle status = %+v", st)
	}

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := c.Codecs(ctx); err != nil {
		t.Fatal(err)
	}
	v, _ := c.Subscribe()
	if st := c.Status(); !st.Running || st.Viewers != 1 {
		t.Errorf("watched status = %+v", st)
	}
	src := d.source("rtsp://od")
	v.Close()
	eventually(t, "on_demand stop after idle", func() bool { return closed(src.closed) && !c.Status().Running })
	if d.count("rtsp://od") != 1 {
		t.Errorf("dials = %d", d.count("rtsp://od"))
	}
}

func TestStatusAndError(t *testing.T) {
	d := newFakeDial(t)
	r := testRegistry(t, d)
	r.AddStream("a", cam("rtsp://ok", "fail://bad"))

	ok := mustChannel(t, r, "a", "0")
	eventually(t, "codecs in status", func() bool { return len(ok.Status().Codecs) == 1 })
	st := ok.Status()
	if !st.Running || st.Codecs[0] != "H264 640x480" || st.Bitrate != 4000 || st.LastError != "" {
		t.Errorf("status = %+v", st)
	}

	bad := mustChannel(t, r, "a", "1")
	eventually(t, "dial error in status", func() bool { return bad.Status().LastError != "" })
	if st := bad.Status(); st.LastError != errRefused.Error() || st.LastErrorAt.IsZero() || len(st.Codecs) != 0 || st.Bitrate != 0 {
		t.Errorf("status = %+v", st)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := bad.Codecs(ctx); !errors.Is(err, errRefused) {
		t.Errorf("Codecs = %v", err)
	}

	// The camera goes away: the session's codecs are gone and the error
	// relay reports reaches the status.
	d.setDown("rtsp://ok", true)
	close(d.source("rtsp://ok").packets)
	eventually(t, "error after disconnect", func() bool {
		st := ok.Status()
		return st.LastError == errRefused.Error() && len(st.Codecs) == 0 && d.count("rtsp://ok") >= 2
	})
	// It comes back: relay reconnects and usable codecs clear the error.
	d.setDown("rtsp://ok", false)
	eventually(t, "reconnect", func() bool { st := ok.Status(); return st.LastError == "" && len(st.Codecs) == 1 })
	if n := d.count("rtsp://ok"); n < 3 {
		t.Errorf("dials = %d", n)
	}
}

func TestEditStreamReplacesWhole(t *testing.T) {
	d := newFakeDial(t)
	r := testRegistry(t, d)
	r.AddStream("a", cam("rtsp://old0", "rtsp://old1"))
	old0 := mustChannel(t, r, "a", "0")
	old1 := mustChannel(t, r, "a", "1")
	v, _ := old0.Subscribe()
	defer v.Close()
	eventually(t, "old running", func() bool { return d.source("rtsp://old0") != nil })

	if err := r.EditStream("a", config.Stream{Name: "new", Channels: map[string]config.Channel{"0": {URL: "rtsp://new0"}}}); err != nil {
		t.Fatal(err)
	}
	// The old channels stop; a viewer sees it through Done.
	if !closed(old0.Done()) || !closed(old1.Done()) {
		t.Fatal("old channels still running")
	}
	eventually(t, "old source closed", func() bool { return closed(d.source("rtsp://old0").closed) })
	if _, err := old0.Codecs(context.Background()); !errors.Is(err, ErrStopped) {
		t.Errorf("Codecs of old channel = %v", err)
	}

	s, _ := r.Stream("a")
	if s.Name != "new" || len(s.Channels) != 1 || s.Channels["0"].URL != "rtsp://new0" {
		t.Errorf("stream = %+v", s)
	}
	if _, err := r.Channel("a", "1"); !errors.Is(err, ErrChannelNotFound) {
		t.Errorf("channel 1 after edit = %v", err)
	}
	eventually(t, "new channel dials", func() bool { return d.count("rtsp://new0") == 1 })
}

func TestChannelDefaults(t *testing.T) {
	d := newFakeDial(t)
	ctx, cancel := context.WithCancel(context.Background())
	r := New(ctx, Options{
		Relay:    relay.Options{Dial: d.dial, Logf: func(string, ...any) {}},
		Defaults: &config.Channel{OnDemand: true},
	})
	t.Cleanup(func() { cancel(); r.Wait() })
	r.AddStream("a", cam("rtsp://x"))
	if c := mustChannel(t, r, "a", "0"); !c.Config().OnDemand || !c.Status().OnDemand {
		t.Error("channel_defaults not applied")
	}
	// The saved config stays as given.
	if s, _ := r.Stream("a"); s.Channels["0"].OnDemand {
		t.Error("defaults leaked into the saved config")
	}
}

// Cancelling the registry context stops every channel and Wait returns.
func TestShutdown(t *testing.T) {
	d := newFakeDial(t)
	ctx, cancel := context.WithCancel(context.Background())
	r := New(ctx, Options{Relay: relay.Options{Dial: d.dial, Logf: func(string, ...any) {}}})
	r.AddStream("a", cam("rtsp://a0", "rtsp://a1"))
	c := mustChannel(t, r, "a", "0")
	eventually(t, "running", func() bool { return d.source("rtsp://a1") != nil })
	cancel()
	done := make(chan struct{})
	go func() { r.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Wait did not return")
	}
	if !closed(c.Done()) || !closed(d.source("rtsp://a1").closed) {
		t.Error("channels not stopped")
	}
}

// SetPush changes the push targets without restarting the source; Output
// runs once per started channel and Wait waits for it.
func TestSetPushAndOutput(t *testing.T) {
	d := newFakeDial(t)
	ctx, cancel := context.WithCancel(context.Background())
	var mu sync.Mutex
	outputs := 0
	reg := New(ctx, Options{Relay: relay.Options{Dial: d.dial, RetryDelay: 10 * time.Millisecond, Logf: func(string, ...any) {}},
		Output: func(c *Channel) {
			mu.Lock()
			outputs++
			mu.Unlock()
			<-c.Done()
		}})
	a := []config.Push{{URL: "rtmp://a/live/k"}}
	if err := reg.AddStream("s", config.Stream{Channels: map[string]config.Channel{"0": {URL: "rtsp://cam", Push: a}}}); err != nil {
		t.Fatal(err)
	}
	c, _ := reg.Channel("s", "0")
	got, changed := c.Push()
	if len(got) != 1 || got[0] != a[0] {
		t.Fatalf("Push = %+v", got)
	}
	got[0].URL = "changed by the caller"
	if p, _ := c.Push(); p[0] != a[0] {
		t.Error("Push returned the channel's own slice")
	}
	b := []config.Push{{URL: "rtmp://b/live/k", Audio: config.AudioNone}}
	if err := reg.SetPush("s", "0", b); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Error("the change was not signalled")
	}
	if p, _ := c.Push(); len(p) != 1 || p[0] != b[0] || c.Config().Push[0] != b[0] {
		t.Errorf("after SetPush: %+v", p)
	}
	if st, _ := reg.Stream("s"); st.Channels["0"].Push[0] != b[0] {
		t.Errorf("registry config: %+v", st)
	}
	if c2, _ := reg.Channel("s", "0"); c2 != c {
		t.Error("SetPush restarted the channel")
	}
	if err := reg.SetPush("s", "9", b); !errors.Is(err, ErrChannelNotFound) {
		t.Errorf("unknown channel: %v", err)
	}
	if err := reg.SetPush("x", "0", b); !errors.Is(err, ErrStreamNotFound) {
		t.Errorf("unknown stream: %v", err)
	}
	cancel()
	reg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if outputs != 1 || d.count("rtsp://cam") > 1 {
		t.Errorf("outputs %d, dials %d", outputs, d.count("rtsp://cam"))
	}
}

func TestChannelSnapshotIsolation(t *testing.T) {
	r := testRegistry(t, newFakeDial(t))
	in := config.Channel{URL: "rtsp://camera", OnDemand: true, ONVIF: &config.ONVIF{Host: "camera"}, Push: []config.Push{{URL: "rtmp://sink/app/key"}}}
	if err := r.AddStream("a", config.Stream{Channels: map[string]config.Channel{"0": in}}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddChannel("a", "1", in); err != nil {
		t.Fatal(err)
	}
	mutate := func(ch config.Channel) { ch.ONVIF.Host = "changed"; ch.Push[0].URL = "changed" }
	mutate(in)
	for _, id := range []string{"0", "1"} {
		c := mustChannel(t, r, "a", id)
		mutate(c.Config())
		mutate(r.Streams()["a"].Channels[id])
		s, _ := r.Stream("a")
		for _, ch := range []config.Channel{c.Config(), s.Channels[id]} {
			if ch.ONVIF.Host != "camera" || ch.Push[0].URL != "rtmp://sink/app/key" {
				t.Errorf("channel %s shares mutable settings", id)
			}
		}
	}
}

func TestOnDemandShutdownDuringFirstViewer(t *testing.T) {
	d := newFakeDial(t)
	for range 200 {
		ctx, cancel := context.WithCancel(context.Background())
		r := New(ctx, Options{Relay: relay.Options{Dial: d.dial}})
		r.AddStream("a", config.Stream{Channels: map[string]config.Channel{"0": {URL: "rtsp://od", OnDemand: true}}})
		c := mustChannel(t, r, "a", "0")
		start := make(chan struct{})
		var callers sync.WaitGroup
		callers.Add(2)
		go func() {
			defer callers.Done()
			<-start
			_, _ = c.Codecs(context.Background())
		}()
		go func() {
			defer callers.Done()
			<-start
			if v, err := c.Subscribe(); err == nil {
				v.Close()
			}
		}()
		close(start)
		cancel()
		r.Wait()
		callers.Wait()
		if _, err := c.Subscribe(); !errors.Is(err, ErrStopped) {
			t.Fatalf("subscribe after shutdown: %v", err)
		}
	}
}
