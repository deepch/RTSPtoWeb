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
	"github.com/deepch/vdk/codec/h264parser"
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

func segmentLines(body string) int {
	n := 0
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "segment/") {
			n++
		}
	}
	return n
}

func mediaSequence(body string) int {
	const prefix = "#EXT-X-MEDIA-SEQUENCE:"
	i := strings.Index(body, prefix)
	if i < 0 {
		return -1
	}
	n := 0
	for _, c := range body[i+len(prefix):] {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

type playlistResult struct {
	code int
	body string
	err  error
}

func fetchPlaylist(url string, timeout time.Duration) playlistResult {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return playlistResult{err: err}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return playlistResult{err: err}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return playlistResult{code: resp.StatusCode, err: err}
	}
	return playlistResult{code: resp.StatusCode, body: string(body)}
}

// TestHLSColdPlaylistHasThreeSegments is the Safari cold start.
// One segment/0 is not a playlist. The first 200 waits until three
// whole segments exist, then the window moves and the media sequence
// grows. The master playlist carries the hvc1 CODECS, and the media
// playlist is fMP4 rather than parts.
func TestHLSColdPlaylistHasThreeSegments(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	codec := h265Codec(t)
	var feed atomic.Pointer[feedSource]
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		f := newFeed(ctx, []av.CodecData{codec})
		feed.Store(f)
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8"
	done := make(chan playlistResult, 1)
	go func() {
		done <- fetchPlaylist(url, 8*time.Second)
	}()
	var f *feedSource
	deadline := time.Now().Add(2 * time.Second)
	for f == nil && time.Now().Before(deadline) {
		f = feed.Load()
		time.Sleep(time.Millisecond)
	}
	if f == nil {
		t.Fatal("hls session did not open")
	}
	f.Add(keyFrame(0), keyFrame(1))
	time.Sleep(400 * time.Millisecond)
	select {
	case res := <-done:
		t.Fatalf("cold playlist returned with one segment (%d)\n%s", res.code, res.body)
	default:
	}
	f.Add(keyFrame(2), keyFrame(3))
	var first playlistResult
	select {
	case first = <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("playlist did not arrive after three segments")
	}
	if first.err != nil {
		t.Fatal(first.err)
	}
	if first.code != http.StatusOK || segmentLines(first.body) < 3 {
		t.Fatalf("first playlist %d has %d segments\n%s", first.code, segmentLines(first.body), first.body)
	}
	if segmentLines(first.body) == 1 && strings.Contains(first.body, "segment/0/") {
		t.Fatalf("cold playlist is one segment/0\n%s", first.body)
	}
	if strings.Contains(first.body, "#EXT-X-PART:") || strings.Contains(first.body, "PRELOAD-HINT") {
		t.Fatalf("playlist is parts-only\n%s", first.body)
	}
	if !strings.Contains(first.body, "file.m4s") || !strings.Contains(first.body, "#EXT-X-MAP:") {
		t.Fatalf("HEVC playlist is not whole fMP4 segments\n%s", first.body)
	}
	if mediaSequence(first.body) != 0 {
		t.Fatalf("first sequence\n%s", first.body)
	}
	resp, err := http.Get(hs.URL + "/stream/demo/channel/0/hls/live/segment/0/file.m4s")
	if err != nil {
		t.Fatal(err)
	}
	seg, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(seg), "moof") {
		t.Fatalf("segment %d moof %v len %d", resp.StatusCode, strings.Contains(string(seg), "moof"), len(seg))
	}
	for i := 4; i <= 10; i++ {
		f.Add(keyFrame(i))
	}
	next := pollPlaylist(t, url, func(body string) bool {
		return mediaSequence(body) > mediaSequence(first.body) && !strings.Contains(body, "segment/0/")
	})
	if mediaSequence(next) <= mediaSequence(first.body) {
		t.Fatalf("MEDIA-SEQUENCE did not grow\n%s", next)
	}
	code, master := getPlaylist(t, hs.URL+"/stream/demo/channel/0/hls/live/master.m3u8", 2*time.Second)
	if code != http.StatusOK || !strings.Contains(master, "CODECS=") || !strings.Contains(master, "hvc1") {
		t.Fatalf("master %d\n%s", code, master)
	}
	if !strings.Contains(master, "index.m3u8") {
		t.Fatalf("master does not open the media playlist\n%s", master)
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
			f.Add(keyFrame(0), keyFrame(1), keyFrame(2))
			go func() {
				time.Sleep(400 * time.Millisecond)
				f.Add(keyFrame(3))
			}()
		}
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8"
	code, first := getPlaylist(t, url, 3*time.Second)
	if code != http.StatusOK || segmentLines(first) < 3 {
		t.Fatalf("first %d\n%s", code, first)
	}
	feed.Load().Add(keyFrame(4))
	// Longer than the idle budget measured from the start of the first
	// request, shorter than a budget measured from its response.
	time.Sleep(700 * time.Millisecond)
	code, next := getPlaylist(t, url, 2*time.Second)
	if opens.Load() != 1 {
		t.Fatalf("cutter recreated (%d opens)\n%s", opens.Load(), next)
	}
	if code != http.StatusOK || segmentLines(next) < 3 || !strings.Contains(next, "segment/3/") {
		t.Fatalf("second %d\n%s", code, next)
	}
	if mediaSequence(next) < 0 {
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
		f.Add(keyFrame(0), keyFrame(1), keyFrame(2), keyFrame(3))
	}()
	first := pollPlaylist(t, url, func(body string) bool {
		return segmentLines(body) >= 3 && mediaSequence(body) == 0
	})
	if segmentLines(first) < 3 {
		t.Fatalf("first playlist\n%s", first)
	}
	f := feed.Load()
	for i := 4; i <= 10; i++ {
		pkt := keyFrame(i)
		pkt.Idx = 4
		pkt.Time = 4 * time.Second
		pkt.Duration = 4 * time.Second
		f.Add(pkt)
	}
	next := pollPlaylist(t, url, func(body string) bool {
		return mediaSequence(body) >= 2 && !strings.Contains(body, "segment/0/")
	})
	if opens.Load() != 1 {
		t.Fatalf("session replaced (%d opens)\n%s", opens.Load(), next)
	}
	if strings.Contains(next, "segment/0/") {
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
			f.Add(keyFrame(0), keyFrame(1), keyFrame(2), keyFrame(3))
		} else {
			f.Add(keyFrame(0), keyFrame(1), keyFrame(2), keyFrame(3), keyFrame(4))
		}
		return f, func() {}, nil
	}
	url := hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8"
	code, first := getPlaylist(t, url, 3*time.Second)
	if code != http.StatusOK || segmentLines(first) < 3 {
		t.Fatalf("first %d\n%s", code, first)
	}
	feed.Load().Fail(errors.New("camera dropped"))
	next := pollPlaylist(t, url, func(body string) bool {
		return opens.Load() >= 2 && segmentLines(body) >= 3
	})
	if opens.Load() < 2 {
		t.Fatalf("stopped cutter was kept (%d opens)\n%s", opens.Load(), next)
	}
}

// TestHLSLLStalledClockStillOpensASegment keeps one low-latency session.
// The first part uses a normal clock. Later frames repeat that timestamp
// and carry an index the codec list does not have. The muxer drops both,
// so the playlist used to stay on part/0.0 with a preload and no segment.
func h264Codec(t *testing.T) h264parser.CodecData {
	t.Helper()
	sps := []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	pps := []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return codec
}

func h264Key(i int) av.Packet {
	return av.Packet{
		IsKeyFrame: true,
		Data:       avcc([]byte{0x65, 0x88, 0x84, byte(i)}),
		Time:       time.Duration(i) * time.Second,
		Duration:   40 * time.Millisecond,
	}
}

// TestH264HLSKeepsTransportStream is the stream that is not HEVC.
// It still waits for three segments, and it still ships MPEG-TS.
func TestH264HLSKeepsTransportStream(t *testing.T) {
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	codec := h264Codec(t)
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
		for i := 0; i <= 3; i++ {
			f.Add(h264Key(i))
		}
	}()
	first := pollPlaylist(t, url, func(body string) bool {
		return segmentLines(body) >= 3 && strings.Contains(body, "segment/0/file.ts")
	})
	if strings.Contains(first, "file.m4s") || strings.Contains(first, "#EXT-X-MAP:") {
		t.Fatalf("H.264 playlist became fMP4\n%s", first)
	}
	for i := 4; i <= 10; i++ {
		feed.Load().Add(h264Key(i))
	}
	next := pollPlaylist(t, url, func(body string) bool {
		return mediaSequence(body) > mediaSequence(first) && strings.Contains(body, "file.ts")
	})
	if strings.Contains(next, "file.m4s") {
		t.Fatalf("H.264 window became fMP4\n%s", next)
	}
	code, master := getPlaylist(t, hs.URL+"/stream/demo/channel/0/hls/live/master.m3u8", 2*time.Second)
	if code != http.StatusOK || !strings.Contains(master, "CODECS=") || !strings.Contains(master, "avc1") || strings.Contains(master, "hvc1") {
		t.Fatalf("H.264 master %d\n%s", code, master)
	}
}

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
