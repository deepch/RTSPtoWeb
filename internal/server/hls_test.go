package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"runtime"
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
// the URL it never sends a key frame, so no segment is ever cut; with
// "switch" it changes its SPS every 30 frames (SignalCodecUpdate).
type genSource struct {
	mu      sync.Mutex
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
	done    chan struct{}
	once    sync.Once
}

// h264CodecLevel returns the test SPS with another level_idc, so the codec
// data differ without being invalid.
func h264CodecLevel(t *testing.T, level byte) av.CodecData {
	sps := append([]byte(nil), testSPS...)
	sps[3] = level
	c, err := h264parser.NewCodecDataFromSPSAndPPS(sps, testPPS)
	if err != nil {
		t.Error(err)
	}
	return c
}

func newGenSource(t *testing.T, keyFrames, switching bool) *genSource {
	s := &genSource{codecs: []av.CodecData{h264CodecLevel(t, 0x1e)}, packets: make(chan *av.Packet), signals: make(chan int), done: make(chan struct{})}
	go func() {
		tick := time.NewTicker(10 * time.Millisecond)
		defer tick.Stop()
		for i := 0; ; i++ {
			if switching && i > 0 && i%30 == 0 {
				s.mu.Lock()
				s.codecs = []av.CodecData{h264CodecLevel(t, byte(0x1e+i/30%2))}
				s.mu.Unlock()
				select {
				case s.signals <- relay.SignalCodecUpdate:
				case <-s.done:
					return
				}
			}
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

func (s *genSource) Codecs() []av.CodecData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.codecs
}

// setCodecs makes the camera send new codecs, as a camera that
// reconnects with another SPS.
func (s *genSource) setCodecs(c []av.CodecData) {
	s.mu.Lock()
	s.codecs = c
	s.mu.Unlock()
	select {
	case s.signals <- relay.SignalCodecUpdate:
	case <-s.done:
	}
}

func (s *genSource) Packets() <-chan *av.Packet { return s.packets }
func (s *genSource) Signals() <-chan int        { return s.signals }
func (s *genSource) Close()                     { s.once.Do(func() { close(s.done) }) }

type hlsEnv struct {
	*testEnv
	dials atomic.Int32
	srcs  sync.Map // URL -> the *genSource dialed last for it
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
			src := newGenSource(t, !strings.Contains(c.URL, "nokey"), strings.Contains(c.URL, "switch"))
			e.srcs.Store(c.URL, src)
			return src, nil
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
		srv.Close()
	})
	e.testEnv = &testEnv{t: t, reg: reg, srv: srv}
	return e
}

const hlsCams = `{"streams": {
	"cam": {"channels": {"0": {"url": "rtsp://cam/1"}}},
	"lazy": {"channels": {"0": {"url": "rtsp://cam/2", "on_demand": true}}},
	"down": {"channels": {"0": {"url": "rtsp://offline/1"}}},
	"still": {"channels": {"0": {"url": "rtsp://nokey/1"}}},
	"switch": {"channels": {"0": {"url": "rtsp://switch/1"}}}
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
		if init.code != http.StatusOK || init.header.Get("Cache-Control") != "no-store" || !strings.Contains(init.body[:16], "ftyp") {
			t.Fatalf("%s init.mp4: %d", cam, init.code)
		}
		for _, seg := range segs {
			got := e.do("GET", base+seg, "")
			if got.code != http.StatusOK || got.header.Get("Cache-Control") != "no-store" || got.header.Get("Content-Type") != "video/mp4" || !strings.Contains(got.body, "moof") {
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

// TestHLSErrors: unknown channels are 404 and an offline camera 503
// (relay.ErrNotReady), in the envelope.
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
	if got.code != http.StatusServiceUnavailable || !strings.Contains(got.body, "connection refused") {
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
	if init := e.do("GET", base+"init.mp4", ""); init.code != http.StatusOK || init.header.Get("Cache-Control") != "no-store" || !strings.Contains(init.body[:16], "ftyp") {
		t.Fatalf("init.mp4: %d", init.code)
	}
	parts := partRe.FindAllString(pl.body, -1)
	if len(parts) == 0 {
		t.Fatalf("no parts in\n%s", pl.body)
	}
	if got := e.do("GET", base+parts[0], ""); got.code != http.StatusOK || got.header.Get("Cache-Control") != "no-store" || !strings.Contains(got.body, "moof") {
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
	e := newHLSEnv(t, strings.Replace(hlsCams, `{"streams"`, `{"server": {"token": {"enable": true, "cache_ttl": "0", "backend": "`+b.URL+`"}}, "streams"`, 1))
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

// TestHLSStatusOf: 502 only for a camera that is connected but silent.
func TestHLSStatusOf(t *testing.T) {
	for err, code := range map[error]int{
		relay.ErrNoPackets: http.StatusBadGateway,
		fmt.Errorf("%w: %w", relay.ErrNotReady, errRefused): http.StatusServiceUnavailable,
		streams.ErrStopped:  http.StatusServiceUnavailable,
		hls.ErrNoVideo:      http.StatusUnsupportedMediaType,
		errPlaylistNotReady: http.StatusServiceUnavailable,
	} {
		if got := hlsStatusOf(err); got != code {
			t.Errorf("%v: %d, want %d", err, got, code)
		}
	}
}

// playlistURIs returns every URI of a playlist: the URI attributes and
// the segment lines.
func playlistURIs(body string) []string {
	var out []string
	for _, l := range strings.Split(body, "\n") {
		switch {
		case l == "":
		case strings.HasPrefix(l, "#"):
			for _, m := range uriAttr.FindAllStringSubmatch(l, -1) {
				out = append(out, m[1])
			}
		default:
			out = append(out, l)
		}
	}
	return out
}

// TestHLSTokenURIs: with the token on, a player that follows the URIs of
// a playlist fetched with ?token= as they are gets every file; the
// blocking LL-HLS reload is rewritten too.
func TestHLSTokenURIs(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req tokenRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Token != "go od&=" {
			w.Write([]byte(`{"status":"0"}`))
			return
		}
		w.Write([]byte(`{"status":"1"}`))
	}))
	t.Cleanup(backend.Close)
	e := newHLSEnv(t, strings.Replace(hlsCams, `{"streams"`, `{"server": {"token": {"enable": true, "backend": "`+backend.URL+`"}}, "streams"`, 1))
	token := "?token=" + url.QueryEscape("go od&=")
	pls := []string{
		"/stream/cam/channel/0/hls/live/index.m3u8" + token,
		"/stream/cam/channel/0/hlsll/live/index.m3u8" + token,
	}
	// a blocking reload of the next segment
	got := e.do("GET", pls[1], "")
	segs := segRe.FindAllStringSubmatch(got.body, -1)
	if got.code != http.StatusOK || len(segs) == 0 {
		t.Fatalf("LL playlist: %d %s", got.code, got.body)
	}
	last, _ := strconv.Atoi(segs[len(segs)-1][1])
	pls = append(pls, fmt.Sprintf("/stream/cam/channel/0/hlsll/live/index.m3u8%s&_HLS_msn=%d", token, last+1))

	for _, pl := range pls {
		got := e.do("GET", pl, "")
		if got.code != http.StatusOK {
			t.Fatalf("%s: %d %s", pl, got.code, got.body)
		}
		base, _ := url.Parse("http://example.com" + pl)
		uris := playlistURIs(got.body)
		if len(uris) < 2 {
			t.Fatalf("%s: uris %q", pl, uris)
		}
		for _, u := range uris {
			ref, err := url.Parse(u)
			if err != nil {
				t.Fatalf("%s: %q: %v", pl, u, err)
			}
			abs := base.ResolveReference(ref)
			if r := e.do("GET", abs.RequestURI(), ""); r.code != http.StatusOK {
				t.Errorf("%s: %s: %d %s", pl, abs.RequestURI(), r.code, r.body)
			}
		}
	}
	// without the token the playlist itself is refused
	if got := e.do("GET", "/stream/cam/channel/0/hls/live/init.mp4", ""); got.code != http.StatusUnauthorized {
		t.Errorf("init.mp4 without token: %d", got.code)
	}
}

// TestHLSCodecChange: while the camera changes its codecs the session
// restarts with a new init segment, and parallel requests never meet a
// missing muxer (that was a nil muxer and a panic, a 500).
func TestHLSCodecChange(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	base := "/stream/switch/channel/0/hlsll/live/"
	var (
		mu    sync.Mutex
		inits = map[string]bool{}
		wg    sync.WaitGroup
	)
	stop := time.Now().Add(2 * time.Second)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for time.Now().Before(stop) {
				file := "init.mp4"
				if i%2 == 1 {
					file = "index.m3u8"
				}
				req := httptest.NewRequest("GET", base+file, nil)
				w := httptest.NewRecorder()
				e.srv.ServeHTTP(w, req)
				switch w.Code {
				case http.StatusOK:
					if file == "init.mp4" {
						mu.Lock()
						inits[w.Body.String()] = true
						mu.Unlock()
					}
				case http.StatusNotFound, http.StatusServiceUnavailable:
					// a closed muxer of the previous codecs
				default:
					t.Errorf("%s: %d %s", file, w.Code, w.Body.String())
					return
				}
			}
		}(i)
	}
	wg.Wait()
	if len(inits) < 2 {
		t.Errorf("%d different init segments, want a new one after the codec change", len(inits))
	}
}

// TestHLSFailedSessionDropped: the kept error of a failed session does
// not keep a deleted channel in the map.
func TestHLSFailedSessionDropped(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	if got := e.do("GET", "/stream/down/channel/0/hls/live/init.mp4", ""); got.code == http.StatusOK {
		t.Fatal("offline camera answered 200")
	}
	size := func() int {
		e.srv.hls.plain.mu.Lock()
		defer e.srv.hls.plain.mu.Unlock()
		return len(e.srv.hls.plain.byCh)
	}
	if n := size(); n != 1 {
		t.Fatalf("%d sessions kept, want the failed one", n)
	}
	if err := e.reg.DeleteStream("down"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "failed session of a deleted channel dropped", func() bool { return size() == 0 })
}

// TestHLSIdleCyclesNoLeak: a session that ends on idle leaves the map
// together with its channel watcher, so idle cycles do not add
// goroutines.
func TestHLSIdleCyclesNoLeak(t *testing.T) {
	e := newHLSEnv(t, hlsCams, func(o *Options) { o.HLS.IdleTimeout = 100 * time.Millisecond })
	path := "/stream/cam/channel/0/hls/live/init.mp4"
	cycle := func() {
		if got := e.do("GET", path, ""); got.code != http.StatusOK {
			t.Fatalf("%d %s", got.code, got.body)
		}
		waitFor(t, "idle session leaves the map", func() bool {
			e.srv.hls.plain.mu.Lock()
			defer e.srv.hls.plain.mu.Unlock()
			return len(e.srv.hls.plain.byCh) == 0
		})
	}
	settled := func() int {
		time.Sleep(100 * time.Millisecond)
		runtime.GC()
		return runtime.NumGoroutine()
	}
	cycle()
	before := settled()
	const cycles = 10
	for range cycles {
		cycle()
	}
	if after := settled(); after > before+cycles/2 {
		t.Errorf("goroutines grew from %d to %d after %d idle cycles", before, after, cycles)
	}
}

// TestHLSCloseEndsSessions: Close returns while sessions run, failed
// sessions are cached and the channels are still up, as at shutdown
// before the registry stops.
func TestHLSCloseEndsSessions(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	if got := e.do("GET", "/stream/cam/channel/0/hls/live/init.mp4", ""); got.code != http.StatusOK {
		t.Fatalf("%d %s", got.code, got.body)
	}
	if got := e.do("GET", "/stream/cam/channel/0/hlsll/live/init.mp4", ""); got.code != http.StatusOK {
		t.Fatalf("%d %s", got.code, got.body)
	}
	if got := e.do("GET", "/stream/down/channel/0/hls/live/init.mp4", ""); got.code == http.StatusOK {
		t.Fatalf("offline camera: %d", got.code)
	}
	done := make(chan struct{})
	go func() {
		e.srv.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return")
	}
	if n := e.srv.hls.plain.count() + e.srv.hls.ll.count(); n != 0 {
		t.Errorf("%d sessions run after Close", n)
	}
}

// TestPlaylistTokenQuery: the token joins a URI that already has a query
// with "&".
func TestPlaylistTokenQuery(t *testing.T) {
	s := &Server{opts: Options{Config: &config.Config{}}}
	s.opts.Config.Server.Token.Enable = true
	rec := &bufferedResponse{header: http.Header{}, code: http.StatusOK}
	rec.body.WriteString(strings.Join([]string{
		"#EXTM3U",
		`#EXT-X-MAP:URI="init.mp4"`,
		`#EXT-X-PART:DURATION=0.2,URI="part0.m4s?v=1"`,
		`#EXT-X-PRELOAD-HINT:TYPE=PART,URI="part1.m4s"`,
		"#EXTINF:1.0,",
		"seg0.m4s",
		"seg1.m4s?_HLS_part=0",
		"",
	}, "\n"))
	r := httptest.NewRequest("GET", "/x/index.m3u8?token="+url.QueryEscape("a&b"), nil)
	s.playlistToken(rec, r)
	want := strings.Join([]string{
		"#EXTM3U",
		`#EXT-X-MAP:URI="init.mp4?token=a%26b"`,
		`#EXT-X-PART:DURATION=0.2,URI="part0.m4s?v=1&token=a%26b"`,
		`#EXT-X-PRELOAD-HINT:TYPE=PART,URI="part1.m4s?token=a%26b"`,
		"#EXTINF:1.0,",
		"seg0.m4s?token=a%26b",
		"seg1.m4s?_HLS_part=0&token=a%26b",
		"",
	}, "\n")
	if got := rec.body.String(); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// TestHLSCodecsChangeBeforeSubscribe: codecs that change between the
// wait for the codecs and Subscribe are those of the muxer.
func TestHLSCodecsChangeBeforeSubscribe(t *testing.T) {
	// registered first, so it runs after the sessions have stopped
	t.Cleanup(func() { testHookSubscribe = nil })
	e := newHLSEnv(t, hlsCams)
	newCodec := h264CodecLevel(t, 0x28)
	var once sync.Once
	testHookSubscribe = func(ch *streams.Channel) {
		once.Do(func() {
			src, _ := e.srcs.Load("rtsp://cam/1")
			src.(*genSource).setCodecs([]av.CodecData{newCodec})
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
				c, err := ch.Codecs(context.Background())
				if err == nil && sameCodecs(c, []av.CodecData{newCodec}) {
					return
				}
			}
			t.Error("timeout: relay has the new codecs")
		})
	}
	got := e.do("GET", "/stream/cam/channel/0/hls/live/init.mp4", "")
	if got.code != http.StatusOK {
		t.Fatalf("%d %s", got.code, got.body)
	}
	sps := newCodec.(h264parser.CodecData).SPS()
	if !strings.Contains(got.body, string(sps)) {
		t.Error("init.mp4 does not carry the SPS sent before Subscribe")
	}
}

// TestHLSAfterClose: a request after Close is answered 503 and starts no
// session.
func TestHLSAfterClose(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	e.srv.Close()
	for _, path := range []string{
		"/stream/cam/channel/0/hls/live/init.mp4",
		"/stream/cam/channel/0/hlsll/live/init.mp4",
		"/stream/cam/channel/0/hls/live/index.m3u8",
	} {
		if got := e.do("GET", path, ""); got.code != http.StatusServiceUnavailable {
			t.Errorf("%s: %d %s", path, got.code, got.body)
		}
	}
	for _, ss := range []*sessions{e.srv.hls.plain, e.srv.hls.ll} {
		ss.mu.Lock()
		n := len(ss.byCh)
		ss.mu.Unlock()
		if n != 0 {
			t.Errorf("%d sessions after Close", n)
		}
	}
}

func TestEndHLS(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	base := "/stream/lazy/channel/0/hls/"
	end := func() int { return e.do("POST", base+"end", "{}").code }
	if end() != 404 {
		t.Fatal("started a missing session")
	}
	playlist := func() string { return e.do("GET", base+"live/index.m3u8", "").body }
	if !strings.Contains(playlist(), "#EXTINF:") || end() != 200 || end() != 200 {
		t.Fatal("end failed")
	}
	final := playlist()
	if !strings.HasSuffix(strings.TrimSpace(final), "#EXT-X-ENDLIST") {
		t.Fatal(final)
	}
	for _, seg := range segRe.FindAllString(final, -1) {
		if e.do("GET", base+"live/"+seg, "").code != 200 {
			t.Fatal(seg)
		}
	}
	time.Sleep(250 * time.Millisecond)
	if final != playlist() {
		t.Fatal("playlist moved")
	}
}

func TestPlaylistReadyLongGOP(t *testing.T) {
	for _, tc := range []struct {
		count    int
		duration string
		ready    bool
	}{
		{0, "0", false}, {1, "12", false}, {2, "10", true}, {3, "4", true}, {4, "2", false}, {5, "2", true}, {2, "bad", false},
	} {
		body := []byte(strings.Repeat("#EXTINF:"+tc.duration+",\nseg/1.m4s\n", tc.count))
		if playlistReady(body, 5, 2*time.Second) != tc.ready {
			t.Fatalf("window %+v", tc)
		}
	}
}

// A cold LL-HLS request can overlap channel replacement. It may observe a
// stopped channel but must never read a mutable map or invoke a nil muxer.
func TestLLHLSPlaylistDuringReload(t *testing.T) {
	e := newHLSEnv(t, hlsCams)
	const path = "/stream/lazy/channel/0/hlsll/live/index.m3u8"
	results := make(chan int, 8)
	for range 8 {
		go func() { results <- e.do("GET", path, "").code }()
	}
	started := e.srv.hls.ll
	waitFor(t, "LL-HLS session startup", func() bool { return started.count() > 0 })
	if got := e.do("GET", "/stream/lazy/channel/0/reload", ""); got.code != 200 {
		t.Fatal(got)
	}
	for range 8 {
		switch code := <-results; code {
		case http.StatusOK, http.StatusServiceUnavailable:
		default:
			t.Fatalf("unexpected playlist response %d", code)
		}
	}
	got := e.do("GET", path, "")
	if got.code != 200 || !strings.Contains(got.body, "#EXTINF:") {
		t.Fatalf("no playlist after reload: %d", got.code)
	}
}
