package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
)

// feedSource is a live packet source. Next blocks until Add or the
// session context ends, so a playlist can be observed between key frames.
type feedSource struct {
	ctx    context.Context
	codecs []av.CodecData
	mu     sync.Mutex
	cond   *sync.Cond
	pkts   []av.Packet
	err    error
}

func newFeed(ctx context.Context, codecs []av.CodecData) *feedSource {
	s := &feedSource{ctx: ctx, codecs: append([]av.CodecData(nil), codecs...)}
	s.cond = sync.NewCond(&s.mu)
	go func() {
		<-ctx.Done()
		s.mu.Lock()
		s.cond.Broadcast()
		s.mu.Unlock()
	}()
	return s
}

func (s *feedSource) Codecs() ([]av.CodecData, error) {
	return append([]av.CodecData(nil), s.codecs...), nil
}

func (s *feedSource) Add(pkts ...av.Packet) {
	s.mu.Lock()
	s.pkts = append(s.pkts, pkts...)
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *feedSource) Fail(err error) {
	s.mu.Lock()
	s.err = err
	s.cond.Broadcast()
	s.mu.Unlock()
}

func (s *feedSource) Next() (av.Packet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.pkts) == 0 {
		if s.err != nil {
			return av.Packet{}, s.err
		}
		if s.ctx.Err() != nil {
			return av.Packet{}, io.EOF
		}
		s.cond.Wait()
	}
	pkt := s.pkts[0]
	s.pkts = s.pkts[1:]
	return pkt, nil
}

func keyFrame(i int) av.Packet {
	return av.Packet{
		IsKeyFrame: true,
		Data:       avcc([]byte{0x26, 0x01, 0xaf, byte(i)}),
		Time:       time.Duration(i) * 4 * time.Second,
		Duration:   40 * time.Millisecond,
	}
}

func getPlaylist(t *testing.T, url string, timeout time.Duration) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body)
}

func pollPlaylist(t *testing.T, url string, ok func(string) bool) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	var last string
	var code int
	for time.Now().Before(deadline) {
		code, last = getPlaylist(t, url, time.Second)
		if code == http.StatusOK && ok(last) {
			return last
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("playlist %d\n%s", code, last)
	return ""
}

// TestHLSPlaylistAdvances keeps one session open while the source sends
// key frames after the first segment. The window has to leave segment/0
// and the media sequence has to grow.
func TestHLSPlaylistAdvances(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	codec := h265Codec(t)
	var feed atomic.Pointer[feedSource]
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		f := newFeed(ctx, []av.CodecData{codec})
		feed.Store(f)
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8"
	go func() {
		var f *feedSource
		for f == nil {
			f = feed.Load()
			time.Sleep(time.Millisecond)
		}
		f.Add(keyFrame(0), keyFrame(1))
	}()
	first := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "segment/0/file.ts") && !strings.Contains(body, "segment/1/file.ts")
	})
	if !strings.Contains(first, "#EXT-X-MEDIA-SEQUENCE:0") {
		t.Fatalf("first playlist\n%s", first)
	}
	f := feed.Load()
	for i := 2; i <= 8; i++ {
		f.Add(keyFrame(i))
	}
	next := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "#EXT-X-MEDIA-SEQUENCE:2") && strings.Contains(body, "segment/2/file.ts")
	})
	if strings.Contains(next, "segment/0/file.ts") {
		t.Fatalf("window still starts at segment/0\n%s", next)
	}
}

// TestHLSSessionSurvivesTheFirstGOP is the live gap: the first playlist
// blocks for a group of pictures, then the client asks again. The idle
// window starts when that playlist is sent. Counting the wait drops the
// cutter, and the next playlist is a new session stuck on segment/0.
func TestHLSSessionSurvivesTheFirstGOP(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	s.idle = time.Second
	codec := h265Codec(t)
	var (
		opens atomic.Int32
		feed  atomic.Pointer[feedSource]
	)
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		n := opens.Add(1)
		f := newFeed(ctx, []av.CodecData{codec})
		if n == 1 {
			feed.Store(f)
			f.Add(keyFrame(0))
			go func() {
				time.Sleep(400 * time.Millisecond)
				f.Add(keyFrame(1))
			}()
		}
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8"
	code, first := getPlaylist(t, url, 3*time.Second)
	if code != http.StatusOK || !strings.Contains(first, "segment/0/file.ts") || strings.Contains(first, "segment/1/file.ts") {
		t.Fatalf("first %d\n%s", code, first)
	}
	feed.Load().Add(keyFrame(2))
	// Longer than the idle budget measured from the start of the first
	// request, shorter than a budget measured from its response.
	time.Sleep(700 * time.Millisecond)
	code, next := getPlaylist(t, url, 2*time.Second)
	if opens.Load() != 1 {
		t.Fatalf("cutter recreated (%d opens)\n%s", opens.Load(), next)
	}
	if code != http.StatusOK || !strings.Contains(next, "segment/1/file.ts") {
		t.Fatalf("second %d\n%s", code, next)
	}
	if !strings.Contains(next, "#EXT-X-MEDIA-SEQUENCE:0") && !strings.Contains(next, "#EXT-X-MEDIA-SEQUENCE:1") {
		t.Fatalf("sequence\n%s", next)
	}
}

func TestHLSLLPartsThenSegment(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	codec := h265Codec(t)
	var feed atomic.Pointer[feedSource]
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		f := newFeed(ctx, []av.CodecData{codec})
		feed.Store(f)
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hlsll/live/index.m3u8"
	go func() {
		var f *feedSource
		for f == nil {
			f = feed.Load()
			time.Sleep(time.Millisecond)
		}
		var pkts []av.Packet
		for i := 0; i <= 7; i++ {
			pkts = append(pkts, videoFrame(time.Duration(i)*40*time.Millisecond, i == 0))
		}
		f.Add(pkts...)
	}()
	first := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "part/0.0.m4s") && !strings.Contains(body, "seg/")
	})
	if strings.Contains(first, "#EXT-X-ENDLIST") {
		t.Fatalf("first playlist ended\n%s", first)
	}
	f := feed.Load()
	var more []av.Packet
	for ts := 8 * 40 * time.Millisecond; ts <= 4*time.Second; ts += 40 * time.Millisecond {
		key := ts == 2040*time.Millisecond || ts == 4*time.Second
		more = append(more, videoFrame(ts, key))
	}
	f.Add(more...)
	next := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "seg/0.m4s") && strings.Count(body, "#EXT-X-PART:") > 1
	})
	if !strings.Contains(next, "part/") || strings.TrimSpace(next) == strings.TrimSpace(first) {
		t.Fatalf("playlist did not grow\n%s", next)
	}
}

// TestHLSForeignFramesAdvanceTheSameSession is the live hole.
// One session stays open: idle is an hour, so the timer cannot replace it.
// After segment/0 the camera sends more key frames, but their index is not
// the codec index and the timestamp does not move. Without a rewrite the
// second segment never appears.
func TestHLSForeignFramesAdvanceTheSameSession(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	s.idle = time.Hour
	codec := h265Codec(t)
	var (
		opens atomic.Int32
		feed  atomic.Pointer[feedSource]
	)
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		opens.Add(1)
		f := newFeed(ctx, []av.CodecData{codec})
		feed.Store(f)
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8"
	go func() {
		var f *feedSource
		for f == nil {
			f = feed.Load()
			time.Sleep(time.Millisecond)
		}
		f.Add(keyFrame(0), keyFrame(1))
	}()
	first := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "segment/0/file.ts") && !strings.Contains(body, "segment/1/file.ts")
	})
	if !strings.Contains(first, "#EXT-X-MEDIA-SEQUENCE:0") {
		t.Fatalf("first playlist\n%s", first)
	}
	f := feed.Load()
	for i := 2; i <= 8; i++ {
		pkt := keyFrame(i)
		pkt.Idx = 4
		pkt.Time = 4 * time.Second
		pkt.Duration = 4 * time.Second
		f.Add(pkt)
	}
	next := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "#EXT-X-MEDIA-SEQUENCE:2") && strings.Contains(body, "segment/2/file.ts")
	})
	if opens.Load() != 1 {
		t.Fatalf("session replaced (%d opens)\n%s", opens.Load(), next)
	}
	if strings.Contains(next, "segment/0/file.ts") {
		t.Fatalf("window still starts at segment/0\n%s", next)
	}
}

// TestHLSStoppedCutterIsReplaced is the session that exits after segment/0.
// Idle is an hour, and the playlist poll must not keep that cutter. The
// next playlist opens a new session that already has the following segment.
func TestHLSStoppedCutterIsReplaced(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	s.idle = time.Hour
	codec := h265Codec(t)
	var (
		opens atomic.Int32
		feed  atomic.Pointer[feedSource]
	)
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		n := opens.Add(1)
		f := newFeed(ctx, []av.CodecData{codec})
		if n == 1 {
			feed.Store(f)
			f.Add(keyFrame(0), keyFrame(1))
		} else {
			f.Add(keyFrame(0), keyFrame(1), keyFrame(2))
		}
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8"
	code, first := getPlaylist(t, url, 3*time.Second)
	if code != http.StatusOK || !strings.Contains(first, "segment/0/file.ts") || strings.Contains(first, "segment/1/file.ts") {
		t.Fatalf("first %d\n%s", code, first)
	}
	feed.Load().Fail(errors.New("camera dropped"))
	next := pollPlaylist(t, url, func(body string) bool {
		return opens.Load() >= 2 && strings.Contains(body, "segment/1/file.ts")
	})
	if opens.Load() < 2 {
		t.Fatalf("stopped cutter was kept (%d opens)\n%s", opens.Load(), next)
	}
}

// TestHLSLLStalledClockStillOpensASegment keeps one low-latency session.
// The first part uses a normal clock. Later frames repeat that timestamp
// and carry an index the codec list does not have. The muxer drops both,
// so the playlist used to stay on part/0.0 with a preload and no segment.
func TestHLSLLStalledClockStillOpensASegment(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	s.idle = time.Hour
	codec := h265Codec(t)
	var (
		opens atomic.Int32
		feed  atomic.Pointer[feedSource]
	)
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		opens.Add(1)
		f := newFeed(ctx, []av.CodecData{codec})
		feed.Store(f)
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hlsll/live/index.m3u8"
	go func() {
		var f *feedSource
		for f == nil {
			f = feed.Load()
			time.Sleep(time.Millisecond)
		}
		var pkts []av.Packet
		for i := 0; i <= 6; i++ {
			pkts = append(pkts, videoFrame(time.Duration(i)*40*time.Millisecond, i == 0))
		}
		f.Add(pkts...)
	}()
	first := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "part/0.0.m4s") && !strings.Contains(body, "seg/")
	})
	f := feed.Load()
	var more []av.Packet
	for i := 0; i < 8; i++ {
		pkt := videoFrame(6*40*time.Millisecond, false)
		pkt.Idx = 3
		more = append(more, pkt)
	}
	key := videoFrame(6*40*time.Millisecond, true)
	key.Idx = 3
	key.Duration = 4 * time.Second
	more = append(more, key)
	f.Add(more...)
	next := pollPlaylist(t, url, func(body string) bool {
		return strings.Contains(body, "seg/0.m4s") && strings.Count(body, "#EXT-X-PART:") > 1
	})
	if opens.Load() != 1 {
		t.Fatalf("session replaced (%d opens)\n%s", opens.Load(), next)
	}
	if !strings.Contains(next, "part/") || strings.TrimSpace(next) == strings.TrimSpace(first) {
		t.Fatalf("playlist did not grow\n%s", next)
	}
}

type relayPackets struct {
	codecs  []av.CodecData
	packets chan *av.Packet
}

func (s *relayPackets) Codecs() []av.CodecData     { return append([]av.CodecData(nil), s.codecs...) }
func (s *relayPackets) Packets() <-chan *av.Packet { return s.packets }
func (s *relayPackets) Signals() <-chan int        { return nil }
func (s *relayPackets) Close()                     {}

// TestSubscribeDeliversTheNextFrame reads the relay the HLS handlers use.
// The second frame has a foreign index and a repeated timestamp. Subscribe
// still delivers it; the cutter used to be the place that dropped it.
func TestSubscribeDeliversTheNextFrame(t *testing.T) {
	codec := h265Codec(t)
	src := &relayPackets{
		codecs:  []av.CodecData{codec},
		packets: make(chan *av.Packet, 4),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := relay.NewHub(ctx, relay.Options{
		Dial: func(relay.Config) (relay.Source, error) { return src, nil },
		Logf: func(string, ...any) {},
	})
	defer hub.Wait()
	if err := hub.Add("demo/0", relay.Config{URL: "rtsp://127.0.0.1/cam", OnDemand: true}); err != nil {
		t.Fatal(err)
	}
	st, ok := hub.Get("demo/0")
	if !ok {
		t.Fatal("missing stream")
	}
	cctx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if _, err := st.Codecs(cctx); err != nil {
		t.Fatal(err)
	}
	v := st.Subscribe()
	defer v.Close()
	src.packets <- &av.Packet{Idx: 0, IsKeyFrame: true, Data: []byte{1}}
	src.packets <- &av.Packet{Idx: 4, IsKeyFrame: true, Data: []byte{2}}
	got := recvRelay(t, v.Packets())
	if !got.IsKeyFrame || len(got.Data) != 1 || got.Data[0] != 1 {
		t.Fatalf("first frame %+v", got)
	}
	got = recvRelay(t, v.Packets())
	if !got.IsKeyFrame || got.Idx != 4 || got.Time != 0 || len(got.Data) != 1 || got.Data[0] != 2 {
		t.Fatalf("subscribe dropped the later frame: %+v", got)
	}
}

func recvRelay(t *testing.T, ch <-chan av.Packet) av.Packet {
	t.Helper()
	select {
	case pkt := <-ch:
		return pkt
	case <-time.After(3 * time.Second):
		t.Fatal("no packet")
	}
	return av.Packet{}
}

func videoFrame(ts time.Duration, key bool) av.Packet {
	nal := []byte{0x02, 0x01, 0xd0}
	if key {
		nal = []byte{0x26, 0x01, 0xaf}
	}
	return av.Packet{
		IsKeyFrame: key,
		Data:       avcc(nal),
		Time:       ts,
		Duration:   40 * time.Millisecond,
	}
}
