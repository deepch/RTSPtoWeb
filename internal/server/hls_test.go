package server

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/hls"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// genSource is a camera that sends 25 fps of H.264, 4 times faster than
// real time, with a key frame every 10 frames (400ms). With "nokey" in
// the URL it never sends a key frame, so no segment is ever cut.
type genSource struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
	done    chan struct{}
	once    sync.Once
}

func newGenSource(t *testing.T, keyFrames bool) *genSource {
	c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	s := &genSource{codecs: []av.CodecData{c}, packets: make(chan *av.Packet), signals: make(chan int), done: make(chan struct{})}
	go func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			key := keyFrames && i%10 == 0
			nal := byte(0x41)
			if key {
				nal = 0x65
			}
			p := &av.Packet{IsKeyFrame: key, Time: time.Duration(i) * 40 * time.Millisecond, Duration: 40 * time.Millisecond,
				Data: []byte{0, 0, 0, 3, nal, 0x88, byte(i)}}
			select {
			case <-tick.C:
			case <-s.done:
				return
			}
			select {
			case s.packets <- p:
			case <-s.done:
				return
			}
		}
	}()
	return s
}

func (s *genSource) Codecs() []av.CodecData     { return s.codecs }
func (s *genSource) Packets() <-chan *av.Packet { return s.packets }
func (s *genSource) Signals() <-chan int        { return s.signals }
func (s *genSource) Close()                     { s.once.Do(func() { close(s.done) }) }

type hlsEnv struct {
	*testEnv
	dials atomic.Int32
}

// newHLSEnv starts a registry whose cameras are genSources and a server
// with short HLS segments.
func newHLSEnv(t *testing.T, cfgJSON string, opts ...func(*Options)) *hlsEnv {
	t.Helper()
	cfg, _, err := config.Parse([]byte(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	e := &hlsEnv{}
	ctx, cancel := context.WithCancel(context.Background())
	reg := streams.New(ctx, streams.Options{Defaults: cfg.ChannelDefaults, Relay: relay.Options{
		Dial: func(c relay.Config) (relay.Source, error) {
			e.dials.Add(1)
			if strings.Contains(c.URL, "offline") {
				return nil, errRefused
			}
			return newGenSource(t, !strings.Contains(c.URL, "nokey")), nil
		},
		RetryDelay:    10 * time.Millisecond,
		IdleTimeout:   200 * time.Millisecond,
		PacketTimeout: time.Second,
		CodecTimeout:  time.Second,
		Logf:          func(string, ...any) {},
	}})
	for id, s := range cfg.Streams {
		if err := reg.AddStream(id, s); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{Config: cfg, TokenTimeout: 200 * time.Millisecond, HLS: HLSOptions{
		HLS:          hls.Options{SegmentDuration: 400 * time.Millisecond},
		LL:           hls.Options{SegmentDuration: 400 * time.Millisecond, PartDuration: 120 * time.Millisecond},
		IdleTimeout:  time.Minute,
		PlaylistWait: 5 * time.Second,
		PlaylistPoll: 20 * time.Millisecond,
	}}
	for _, f := range opts {
		f(&o)
	}
	srv := New(reg, o)
	t.Cleanup(func() {
		cancel()
		reg.Wait()
		srv.hls.plain.wait()
		srv.hls.ll.wait()
	})
	e.testEnv = &testEnv{t: t, reg: reg, srv: srv}
	return e
}

const hlsCams = `{"streams": {
	"cam": {"channels": {"0": {"url": "rtsp://cam/1"}}},
	"lazy": {"channels": {"0": {"url": "rtsp://cam/2", "on_demand": true}}},
	"down": {"channels": {"0": {"url": "rtsp://offline/1"}}},
	"still": {"channels": {"0": {"url": "rtsp://nokey/1"}}}
}}`

var (
	segRe  = regexp.MustCompile(`seg/(\d+)\.m4s`)
	partRe = regexp.MustCompile(`part/(\d+)\.(\d+)\.m4s`)
)

// waitFor polls until cond holds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestHLS: the master route serves fMP4 HLS, and the first playlist
// already holds 5 segments, as in master.
func TestHLS(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	for _, cam := range []string{"cam", "lazy"} {
		base := "/stream/" + cam + "/channel/0/hls/live/"
		pl := e.do("GET", base+"index.m3u8", "")
		if pl.code != http.StatusOK || pl.header.Get("Content-Type") != "application/vnd.apple.mpegurl" {
			t.Fatalf("%s playlist: %d %q %s", cam, pl.code, pl.header.Get("Content-Type"), pl.body)
		}
		segs := segRe.FindAllString(pl.body, -1)
		if len(segs) < 5 || strings.Contains(pl.body, "#EXT-X-PART") {
			t.Fatalf("%s: first playlist has %d segments:\n%s", cam, len(segs), pl.body)
		}
		init := e.do("GET", base+"init.mp4", "")
		if init.code != http.StatusOK || !strings.Contains(init.body[:16], "ftyp") {
			t.Fatalf("%s init.mp4: %d", cam, init.code)
		}
		for _, seg := range segs {
			got := e.do("GET", base+seg, "")
			if got.code != http.StatusOK || got.header.Get("Content-Type") != "video/mp4" || !strings.Contains(got.body, "moof") {
				t.Fatalf("%s %s: %d", cam, seg, got.code)
			}
		}
	}
}

// TestHLSPlaylistTimeout: a playlist that does not fill in time is 503
// in the envelope; master answered 200 with nothing.
func TestHLSPlaylistTimeout(t *testing.T) {
	e := newHLSEnv(t, hlsCams, func(o *Options) { o.HLS.PlaylistWait = 300 * time.Millisecond })
	for _, path := range []string{"/stream/still/channel/0/hls/live/index.m3u8", "/stream/still/channel/0/hlsll/live/index.m3u8"} {
		start := time.Now()
		got := e.do("GET", path, "")
		if got.code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d %s", path, got.code, got.body)
		}
		if st, p := envelope(t, got); st != 0 || p != errPlaylistNotReady.Error() {
			t.Errorf("%s: body %s", path, got.body)
		}
		if d := time.Since(start); d < 300*time.Millisecond || d > 3*time.Second {
			t.Errorf("%s: answered after %v", path, d)
		}
	}
}

// TestHLSErrors: unknown channels are 404 and an offline camera 502, in
// the envelope.
func TestHLSErrors(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	for _, path := range []string{
		"/stream/nope/channel/0/hls/live/index.m3u8",
		"/stream/cam/channel/9/hlsll/live/init.mp4",
	} {
		got := e.do("GET", path, "")
		if got.code != http.StatusNotFound {
			t.Errorf("%s: %d", path, got.code)
		}
		if st, p := envelope(t, got); st != 0 || p != errStreamNotFound.Error() {
			t.Errorf("%s: body %s", path, got.body)
		}
	}
	got := e.do("GET", "/stream/down/channel/0/hls/live/index.m3u8", "")
	if got.code != http.StatusBadGateway || !strings.Contains(got.body, "connection refused") {
		t.Errorf("offline camera: %d %s", got.code, got.body)
	}
	if got := e.do("GET", "/stream/cam/channel/0/hls/live/nothing.ts", ""); got.code != http.StatusNotFound {
		t.Errorf("unknown file: %d", got.code)
	}
}

// TestHLSLL: init, parts and segments of the master LL route, and
// blocking reloads that wait for exactly the requested part or segment
// (plan 1.4.1); master returned at the next part.
func TestHLSLL(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	base := "/stream/cam/channel/0/hlsll/live/"
	pl := e.do("GET", base+"index.m3u8", "")
	if pl.code != http.StatusOK {
		t.Fatalf("playlist: %d %s", pl.code, pl.body)
	}
	for _, want := range []string{"#EXT-X-PART-INF:PART-TARGET=0.12000", "#EXT-X-PRELOAD-HINT", "CAN-BLOCK-RELOAD=YES", "#EXTINF:", "#EXT-X-MAP:URI=\"init.mp4\""} {
		if !strings.Contains(pl.body, want) {
			t.Errorf("no %q in\n%s", want, pl.body)
		}
	}
	if init := e.do("GET", base+"init.mp4", ""); init.code != http.StatusOK || !strings.Contains(init.body[:16], "ftyp") {
		t.Fatalf("init.mp4: %d", init.code)
	}
	parts := partRe.FindAllString(pl.body, -1)
	if len(parts) == 0 {
		t.Fatalf("no parts in\n%s", pl.body)
	}
	if got := e.do("GET", base+parts[0], ""); got.code != http.StatusOK || !strings.Contains(got.body, "moof") {
		t.Fatalf("%s: %d", parts[0], got.code)
	}
	segs := segRe.FindAllStringSubmatch(pl.body, -1)
	last, _ := strconv.Atoi(segs[len(segs)-1][1])

	// A segment two ahead: the reload blocks until it is complete.
	msn := last + 2
	got := e.do("GET", fmt.Sprintf("%sindex.m3u8?_HLS_msn=%d", base, msn), "")
	if got.code != http.StatusOK || !strings.Contains(got.body, fmt.Sprintf("seg/%d.m4s", msn)) {
		t.Fatalf("_HLS_msn=%d: %d\n%s", msn, got.code, got.body)
	}

	// A part three ahead of the preload hint: not the next part, that
	// one.
	open := msn + 1
	got = e.do("GET", fmt.Sprintf("%sindex.m3u8?_HLS_msn=%d&_HLS_part=2", base, open), "")
	want := fmt.Sprintf("part/%d.2.m4s", open)
	if got.code != http.StatusOK || !strings.Contains(got.body, want) && !strings.Contains(got.body, fmt.Sprintf("seg/%d.m4s", open)) {
		t.Fatalf("_HLS_part: %d, no %s in\n%s", got.code, want, got.body)
	}
	// and the blocking part request itself
	if got := e.do("GET", fmt.Sprintf("%spart/%d.0.m4s", base, open+1), ""); got.code != http.StatusOK {
		t.Errorf("blocking part: %d", got.code)
	}
}

// TestHLSSessionOnRequest (#415): no session before a request, an
// on-demand camera stays off; after IdleTimeout without requests the
// session stops and the camera disconnects; a request starts it again.
func TestHLSSessionOnRequest(t *testing.T) {
	e := newHLSEnv(t, hlsCams, func(o *Options) { o.HLS.IdleTimeout = 300 * time.Millisecond })
	time.Sleep(200 * time.Millisecond)
	if n := e.srv.hls.plain.count() + e.srv.hls.ll.count(); n != 0 {
		t.Fatalf("%d sessions before any request", n)
	}
	ch, err := e.reg.Channel("lazy", "0")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Status().Running {
		t.Fatal("on-demand camera connected without a request")
	}

	for _, kind := range []string{"hls", "hlsll"} {
		ss := e.srv.hls.plain
		if kind == "hlsll" {
			ss = e.srv.hls.ll
		}
		path := "/stream/lazy/channel/0/" + kind + "/live/index.m3u8"
		if got := e.do("GET", path, ""); got.code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, got.code, got.body)
		}
		if n := ss.count(); n != 1 {
			t.Fatalf("%s: %d sessions", kind, n)
		}
		waitFor(t, kind+" session stops without requests", func() bool { return ss.count() == 0 })
		waitFor(t, "on-demand camera disconnects", func() bool { return !ch.Status().Running })
		if got := e.do("GET", path, ""); got.code != http.StatusOK {
			t.Fatalf("%s again: %d", path, got.code)
		}
		if n := ss.count(); n != 1 {
			t.Fatalf("%s again: %d sessions", kind, n)
		}
	}
}

// TestHLSChannelStops: deleting or editing the channel ends its session
// (Channel.Done) and the next request uses the new channel.
func TestHLSChannelStops(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	path := "/stream/cam/channel/0/hlsll/live/index.m3u8"
	if got := e.do("GET", path, ""); got.code != http.StatusOK {
		t.Fatalf("%d %s", got.code, got.body)
	}
	if err := e.reg.EditChannel("cam", "0", config.Channel{URL: "rtsp://cam/3"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session of the edited channel stops", func() bool { return e.srv.hls.ll.count() == 0 })
	if got := e.do("GET", path, ""); got.code != http.StatusOK {
		t.Fatalf("after edit: %d %s", got.code, got.body)
	}
	if err := e.reg.DeleteStream("cam"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "session of the deleted channel stops", func() bool { return e.srv.hls.ll.count() == 0 })
	e.srv.hls.ll.mu.Lock()
	n := len(e.srv.hls.ll.byCh)
	e.srv.hls.ll.mu.Unlock()
	if n != 0 {
		t.Errorf("%d sessions kept for stopped channels", n)
	}
	if got := e.do("GET", path, ""); got.code != http.StatusNotFound {
		t.Errorf("after delete: %d", got.code)
	}
}

// TestHLSToken: every HLS and LL-HLS file asks the token backend with
// proto HLS, the segments and parts included (master did not), and a
// refusal is 401/403 in the envelope.
func TestHLSToken(t *testing.T) {
	b := newTokenBackend(t)
	e := newHLSEnv(t, strings.Replace(hlsCams, `{"streams"`, `{"server": {"token": {"enable": true, "backend": "`+b.URL+`"}}, "streams"`, 1))
	files := []string{"hls/live/index.m3u8", "hls/live/init.mp4", "hls/live/seg/0.m4s",
		"hlsll/live/index.m3u8", "hlsll/live/init.mp4", "hlsll/live/seg/0.m4s", "hlsll/live/part/0.0.m4s"}
	for _, f := range files {
		path := "/stream/cam/channel/0/" + f
		b.set(`{"status":"0"}`, 0)
		for query, code := range map[string]int{"": http.StatusUnauthorized, "?token=bad": http.StatusForbidden} {
			got := e.do("GET", path+query, "")
			if got.code != code {
				t.Errorf("%s%s refused: %d, want %d", path, query, got.code, code)
			}
			if st, p := envelope(t, got); st != 0 || p != errUnauthorized.Error() {
				t.Errorf("%s: body %s", path, got.body)
			}
		}
		b.set(`{"status":"1"}`, 0)
		if got := e.do("GET", path+"?token=good", ""); got.code != http.StatusOK {
			t.Errorf("%s allowed: %d %s", path, got.code, got.body)
		}
		req, _, _ := b.last()
		if req.Proto != ProtoHLS || req.Stream != "cam" || req.Channel != "0" || req.Token != "good" {
			t.Errorf("%s: backend got %+v", path, req)
		}
	}
}
