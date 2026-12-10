package httpapi

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av"
)

// feedSource is a live packet source. Next blocks until Add or the
// session context ends, so a playlist can be observed between key frames.
type feedSource struct {
	ctx    context.Context
	codecs []av.CodecData
	mu     sync.Mutex
	cond   *sync.Cond
	pkts   []av.Packet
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

func (s *feedSource) Next() (av.Packet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.pkts) == 0 {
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
