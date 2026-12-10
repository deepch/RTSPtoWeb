package httpapi

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/ts"
)

// tsWindow is how many finished segments the live playlist keeps.
// The names match internal/server: segment/{seq}/file.ts.
const tsWindow = 6

// minLiveSegments is the smallest playlist Safari will start from.
// A cold live playlist of one segment stays on the first group of
// pictures, and the native player draws nothing.
const minLiveSegments = 3

// tsLive cuts a live stream on video key frames.
// internal/server.CutHLSTS reads until EOF and numbers every cut from zero,
// so a camera that does not end cannot use it. This window is the HTTP
// process's copy of that cut, with the same playlist names.
type tsLive struct {
	mu       sync.Mutex
	cond     *sync.Cond
	codecs   []av.CodecData
	video    int8
	segs     []tsSeg
	max      time.Duration
	seq      int
	gop      []av.Packet
	start    time.Duration
	finished bool
	last     time.Duration
	haveTime bool
}

type tsSeg struct {
	seq  int
	dur  time.Duration
	data []byte
}

func newTSLive(codecs []av.CodecData) (*tsLive, error) {
	video := int8(-1)
	for i, c := range codecs {
		if c != nil && c.Type().IsVideo() {
			video = int8(i)
			break
		}
	}
	if video < 0 {
		return nil, errorsNoVideo
	}
	t := &tsLive{
		codecs: append([]av.CodecData(nil), codecs...),
		video:  video,
	}
	t.cond = sync.NewCond(&t.mu)
	return t, nil
}

func (t *tsLive) run(src server.Source) {
	defer func() {
		t.mu.Lock()
		_ = t.flush(gopEnd(t.gop))
		t.finished = true
		t.cond.Broadcast()
		t.mu.Unlock()
	}()
	for {
		pkt, err := src.Next()
		if err != nil {
			return
		}
		pkt.Data = append([]byte(nil), pkt.Data...)
		t.mu.Lock()
		err = t.push(pkt)
		t.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (t *tsLive) push(pkt av.Packet) error {
	pkt = server.NormalizeLive(t.codecs, pkt, &t.last, &t.haveTime)
	if len(t.gop) == 0 {
		if pkt.Idx != t.video || !pkt.IsKeyFrame {
			return nil
		}
		t.start = pkt.Time
		t.gop = append(t.gop, pkt)
		return nil
	}
	if pkt.Idx == t.video && pkt.IsKeyFrame {
		if err := t.flush(pkt.Time); err != nil {
			return err
		}
		t.start = pkt.Time
		t.gop = append(t.gop, pkt)
		return nil
	}
	t.gop = append(t.gop, pkt)
	return nil
}

func (t *tsLive) flush(end time.Duration) error {
	if len(t.gop) == 0 {
		return nil
	}
	dur := end - t.start
	if dur <= 0 {
		dur = t.gop[len(t.gop)-1].Duration
	}
	if dur <= 0 {
		dur = time.Millisecond
	}
	data, err := muxTS(t.codecs, t.gop)
	if err != nil {
		return err
	}
	t.segs = append(t.segs, tsSeg{seq: t.seq, dur: dur, data: data})
	t.seq++
	if len(t.segs) > tsWindow {
		t.segs = append([]tsSeg(nil), t.segs[len(t.segs)-tsWindow:]...)
	}
	if dur > t.max {
		t.max = dur
	}
	t.gop = nil
	t.cond.Broadcast()
	return nil
}

func (t *tsLive) alive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.finished
}

func (t *tsLive) wait(ctx context.Context) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	// The callback takes the same lock as Wait, so a cancel cannot
	// broadcast into the gap before Wait and leave the handler blocked.
	var canceled bool
	stop := context.AfterFunc(ctx, func() {
		t.mu.Lock()
		canceled = true
		t.cond.Broadcast()
		t.mu.Unlock()
	})
	defer stop()
	for len(t.segs) < minLiveSegments && !t.finished && !canceled {
		t.cond.Wait()
	}
	// The client gave up while the camera is still open. A short
	// playlist here is the cold one-segment response.
	if canceled && !t.finished {
		return false
	}
	return len(t.segs) > 0
}

func (t *tsLive) master() string {
	return masterPlaylist(t.codecs, 4)
}

func (t *tsLive) playlist() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	target := 1
	if t.max > 0 {
		if s := int(math.Ceil(t.max.Seconds())); s > target {
			target = s
		}
	}
	mediaSeq := 0
	if len(t.segs) > 0 {
		mediaSeq = t.segs[0].seq
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", target)
	b.WriteString("#EXT-X-VERSION:4\n")
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n", mediaSeq)
	for _, seg := range t.segs {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\nsegment/%d/file.ts\n", seg.dur.Seconds(), seg.seq)
	}
	return b.String()
}

func (t *tsLive) segment(seq int) ([]byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, seg := range t.segs {
		if seg.seq == seq {
			return append([]byte(nil), seg.data...), true
		}
	}
	return nil, false
}

func gopEnd(gop []av.Packet) time.Duration {
	if len(gop) == 0 {
		return 0
	}
	return gop[len(gop)-1].Time
}

func muxTS(codecs []av.CodecData, pkts []av.Packet) ([]byte, error) {
	var buf bytes.Buffer
	mux := ts.NewMuxer(&buf)
	mux.PaddingToMakeCounterCont = true
	if err := mux.WriteHeader(codecs); err != nil {
		return nil, err
	}
	for _, pkt := range pkts {
		if err := mux.WritePacket(pkt); err != nil {
			return nil, err
		}
	}
	if err := mux.WriteTrailer(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

var errorsNoVideo = errors.New("no video track")

func (s *Server) hlsStart(_ context.Context, src server.Source) (*running, error) {
	codecs, err := codecsPassed(src)
	if err != nil {
		return nil, err
	}
	// HEVC in MPEG-TS stays blank in Safari even after several segments.
	// Whole fMP4 segments are what the native player can draw. H.264
	// keeps the transport-stream window.
	if hevcVideo(codecs) {
		live, err := newFMP4Live(codecs)
		if err != nil {
			return nil, err
		}
		r := &running{cancel: func() {}, mp: live}
		go live.run(src)
		return r, nil
	}
	live, err := newTSLive(codecs)
	if err != nil {
		return nil, err
	}
	r := &running{cancel: func() {}, ts: live}
	go live.run(src)
	return r, nil
}

// mediaSession is the cutter for an HLS playlist or segment request.
// A cutter that already answered and then stopped is dropped, so this
// request opens another one. Otherwise a dead cutter stays in the map and
// every poll extends its idle timer, which keeps answering segment/0.
// replace is false for a segment or init file. Those bytes stay available
// after the cutter stops. Replacing the session there would lose the file
// the playlist just named.
func (s *Server) mediaSession(streamID, channelID string, replace bool) (*running, error) {
	key := "ts\x00" + streamID + "\x00" + channelID
	run, err := s.once("ts", streamID, channelID, s.hlsStart)
	if err != nil {
		return nil, err
	}
	if replace && run.wasNoted() && !run.healthy() {
		s.retire(key, run)
		run, err = s.once("ts", streamID, channelID, s.hlsStart)
		if err != nil {
			return nil, err
		}
	}
	if run.healthy() {
		run.touch(s.idleTimeout())
	}
	return run, nil
}

// keep refreshes the idle timer while a playlist request is blocked on
// the next groups of pictures. Three segments take longer than one, and
// that wait must not retire the cutter before the playlist is sent.
func (s *Server) keep(run *running, ctx context.Context) func() {
	run.touch(s.idleTimeout())
	done := make(chan struct{})
	go func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-tick.C:
				run.touch(s.idleTimeout())
			}
		}
	}()
	return func() { close(done) }
}

func (run *running) waitPlaylist(ctx context.Context) bool {
	if run.mp != nil {
		return run.mp.wait(ctx)
	}
	if run.ts != nil {
		return run.ts.wait(ctx)
	}
	return false
}

func (run *running) playlist() string {
	if run.mp != nil {
		return run.mp.playlist()
	}
	if run.ts != nil {
		return run.ts.playlist()
	}
	return ""
}

func (run *running) master() string {
	if run.mp != nil {
		return run.mp.master()
	}
	if run.ts != nil {
		return run.ts.master()
	}
	return ""
}

func (s *Server) llStart(_ context.Context, src server.Source) (*running, error) {
	h, err := server.NewHLSLL(src)
	if err != nil {
		return nil, err
	}
	if err := h.AddViewer(); err != nil {
		h.Close()
		return nil, err
	}
	go func() {
		_ = h.WriteFrom(src)
		h.Close()
	}()
	return &running{cancel: func() {}, hls: h}, nil
}

func (s *Server) llSession(streamID, channelID string) (*server.HLSLL, error) {
	key := "ll\x00" + streamID + "\x00" + channelID
	run, err := s.once("ll", streamID, channelID, s.llStart)
	if err != nil {
		return nil, err
	}
	if run.wasNoted() && !run.hls.Ready() {
		s.retire(key, run)
		run, err = s.once("ll", streamID, channelID, s.llStart)
		if err != nil {
			return nil, err
		}
	}
	if run.hls.Ready() {
		run.touch(s.idleTimeout())
	}
	return run.hls, nil
}

// note starts the idle window again. The first playlist blocks until a
// segment exists, and that wait is one group of pictures. Counting the
// wait as idle drops the cutter before the client asks again, so the next
// playlist is a new session and starts over at segment/0.
// A cutter that has already stopped is not refreshed. A poll would
// otherwise keep a dead window that only has segment/0.
func (s *Server) note(kind, streamID, channelID string) {
	key := kind + "\x00" + streamID + "\x00" + channelID
	s.mu.Lock()
	run := s.live[key]
	s.mu.Unlock()
	if run == nil {
		return
	}
	run.markNoted()
	if run.healthy() {
		run.touch(s.idleTimeout())
	}
}

// retire drops a stopped cutter. The next request can open another one.
func (s *Server) retire(key string, run *running) {
	run.stopTimer()
	s.mu.Lock()
	if s.live[key] == run {
		delete(s.live, key)
	}
	s.mu.Unlock()
	if run.cancel != nil {
		run.cancel()
	}
}

func (s *Server) once(kind, streamID, channelID string, start func(context.Context, server.Source) (*running, error)) (*running, error) {
	key := kind + "\x00" + streamID + "\x00" + channelID
	s.mu.Lock()
	if s.root.Err() != nil {
		s.mu.Unlock()
		return nil, s.root.Err()
	}
	if run, ok := s.live[key]; ok {
		s.mu.Unlock()
		return run, nil
	}
	if g, ok := s.gates[key]; ok {
		s.mu.Unlock()
		<-g.done
		return g.run, g.err
	}
	g := &gate{done: make(chan struct{})}
	s.gates[key] = g
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(s.root)
	src, done, err := s.open(ctx, streamID, channelID)
	var run *running
	if err == nil {
		run, err = start(ctx, src)
	}
	if err != nil {
		if done != nil {
			done()
		}
		cancel()
	} else {
		run.cancel = func() {
			cancel()
			done()
		}
		s.arm(key, run)
	}

	s.mu.Lock()
	delete(s.gates, key)
	if err == nil {
		s.live[key] = run
	}
	g.run, g.err = run, err
	close(g.done)
	s.mu.Unlock()
	return run, err
}

func (s *Server) idleTimeout() time.Duration {
	if s.idle > 0 {
		return s.idle
	}
	return idleFor
}

func (s *Server) arm(key string, run *running) {
	run.mu.Lock()
	run.timer = time.AfterFunc(s.idleTimeout(), func() {
		run.stopTimer()
		s.mu.Lock()
		if s.live[key] == run {
			delete(s.live, key)
		}
		s.mu.Unlock()
		run.cancel()
	})
	run.mu.Unlock()
}

func (run *running) touch(idle time.Duration) {
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.timer != nil {
		run.timer.Reset(idle)
	}
}

func (run *running) markNoted() {
	run.mu.Lock()
	run.noted = true
	run.mu.Unlock()
}

func (run *running) wasNoted() bool {
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.noted
}

func (run *running) healthy() bool {
	if run.ts != nil {
		return run.ts.alive()
	}
	if run.mp != nil {
		return run.mp.alive()
	}
	if run.hls != nil {
		return run.hls.Ready()
	}
	return false
}

func (run *running) stopTimer() {
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.timer != nil {
		run.timer.Stop()
		run.timer = nil
	}
}
