package httpapi

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/fmp4"
)

// fmp4Live cuts a live HEVC stream into whole fMP4 segments, one group of
// pictures each. Safari does not draw HEVC carried in MPEG-TS, and it does
// not draw a parts-only low-latency playlist. The media playlist names
// init.mp4 and segment/{seq}/file.m4s. There are no parts and no preload hint.
type fmp4Live struct {
	mu       sync.Mutex
	cond     *sync.Cond
	codecs   []av.CodecData
	sub      []av.CodecData
	idx      map[int8]int8
	video    int8
	segs     []tsSeg
	max      time.Duration
	seq      int
	gop      []av.Packet
	start    time.Duration
	base     time.Duration
	based    bool
	init     []byte
	finished bool
	last     time.Duration
	haveTime bool
}

func hevcVideo(codecs []av.CodecData) bool {
	for _, c := range codecs {
		if c != nil && c.Type().IsVideo() {
			return c.Type() == av.H265
		}
	}
	return false
}

func newFMP4Live(codecs []av.CodecData) (*fmp4Live, error) {
	sub, srcOf, err := fmp4Tracks(codecs)
	if err != nil {
		return nil, err
	}
	probe, err := fmp4.NewMovie(sub)
	if err != nil {
		return nil, err
	}
	_, _, init := probe.MovieHeader()
	idx := map[int8]int8{}
	video := int8(-1)
	for n, src := range srcOf {
		idx[src] = int8(n)
		if sub[n].Type().IsVideo() {
			video = int8(n)
		}
	}
	t := &fmp4Live{
		codecs: append([]av.CodecData(nil), codecs...),
		sub:    sub,
		idx:    idx,
		video:  video,
		init:   append([]byte(nil), init...),
	}
	t.cond = sync.NewCond(&t.mu)
	return t, nil
}

func fmp4Tracks(codecs []av.CodecData) (sub []av.CodecData, srcOf []int8, err error) {
	audio, video := false, false
	for i, c := range codecs {
		if c == nil {
			continue
		}
		switch c.Type() {
		case av.H264, av.H265, av.AAC, av.OPUS:
		default:
			continue
		}
		if c.Type().IsAudio() {
			if audio {
				continue
			}
			audio = true
		} else if video {
			continue
		} else {
			video = true
		}
		sub = append(sub, c)
		srcOf = append(srcOf, int8(i))
	}
	if !video {
		return nil, nil, errorsNoVideo
	}
	return sub, srcOf, nil
}

func (t *fmp4Live) run(src server.Source) {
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

func (t *fmp4Live) push(pkt av.Packet) error {
	pkt = server.NormalizeLive(t.codecs, pkt, &t.last, &t.haveTime)
	n, ok := t.idx[pkt.Idx]
	if !ok {
		return nil
	}
	pkt.Idx = n
	if len(t.gop) == 0 {
		if pkt.Idx != t.video || !pkt.IsKeyFrame {
			return nil
		}
		if !t.based {
			t.base = pkt.Time
			t.based = true
		}
	}
	if pkt.Time < t.base {
		return nil
	}
	pkt.Time -= t.base
	if pkt.Idx == t.video && pkt.IsKeyFrame && len(t.gop) > 0 {
		if err := t.flush(pkt.Time); err != nil {
			return err
		}
		t.start = pkt.Time
		t.gop = append(t.gop, pkt)
		return nil
	}
	if len(t.gop) == 0 {
		t.start = pkt.Time
	}
	t.gop = append(t.gop, pkt)
	return nil
}

func (t *fmp4Live) flush(end time.Duration) error {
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
	data, err := muxFMP4(t.sub, t.gop, t.seq)
	if err != nil {
		return err
	}
	if len(data) == 0 {
		return nil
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

func (t *fmp4Live) alive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.finished
}

func (t *fmp4Live) wait(ctx context.Context) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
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
	if canceled && !t.finished {
		return false
	}
	return len(t.segs) > 0
}

func (t *fmp4Live) playlist() string {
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
	b.WriteString("#EXT-X-VERSION:7\n")
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n", mediaSeq)
	b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	b.WriteString("#EXT-X-MAP:URI=\"init.mp4\"\n")
	for _, seg := range t.segs {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\nsegment/%d/file.m4s\n", seg.dur.Seconds(), seg.seq)
	}
	return b.String()
}

func (t *fmp4Live) master() string {
	return masterPlaylist(t.sub, 7)
}

func (t *fmp4Live) initSegment() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]byte(nil), t.init...)
}

func (t *fmp4Live) segment(seq int) ([]byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, seg := range t.segs {
		if seg.seq == seq {
			return append([]byte(nil), seg.data...), true
		}
	}
	return nil, false
}

func masterPlaylist(codecs []av.CodecData, version int) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	fmt.Fprintf(&b, "#EXT-X-VERSION:%d\n", version)
	b.WriteString("#EXT-X-STREAM-INF:")
	b.WriteString(streamInf(codecs))
	b.WriteString("\nindex.m3u8\n")
	return b.String()
}

func streamInf(codecs []av.CodecData) string {
	var b strings.Builder
	b.WriteString("BANDWIDTH=2000000")
	if w, h := frameSize(codecs); w > 0 && h > 0 {
		fmt.Fprintf(&b, ",RESOLUTION=%dx%d", w, h)
	}
	fmt.Fprintf(&b, ",CODECS=\"%s\"", codecTags(codecs))
	return b.String()
}

func codecTags(codecs []av.CodecData) string {
	var tags []string
	var audio string
	for _, c := range codecs {
		if c == nil {
			continue
		}
		tag := ""
		if c.Type() == av.OPUS {
			tag = "opus"
		} else if with, ok := c.(interface{ Tag() string }); ok {
			tag = with.Tag()
		}
		if tag == "" {
			continue
		}
		if c.Type().IsVideo() && len(tags) == 0 {
			tags = append(tags, tag)
			continue
		}
		if c.Type().IsAudio() && audio == "" {
			audio = tag
		}
	}
	if audio != "" {
		tags = append(tags, audio)
	}
	return strings.Join(tags, ",")
}

type sizedPicture interface {
	Width() int
	Height() int
}

func frameSize(codecs []av.CodecData) (int, int) {
	for _, c := range codecs {
		if c == nil || !c.Type().IsVideo() {
			continue
		}
		s, ok := c.(sizedPicture)
		if !ok {
			return 0, 0
		}
		return s.Width(), s.Height()
	}
	return 0, 0
}

func muxFMP4(codecs []av.CodecData, pkts []av.Packet, seq int) ([]byte, error) {
	frag, err := fmp4.NewMovie(codecs)
	if err != nil {
		return nil, err
	}
	last := map[int8]av.Packet{}
	for _, pkt := range pkts {
		if err := frag.WritePacket(pkt); err != nil {
			return nil, err
		}
		last[pkt.Idx] = pkt
	}
	for idx, pkt := range last {
		dur := pkt.Duration
		if dur <= 0 {
			dur = time.Millisecond
		}
		// The fragmenter holds the newest packet of each track. This
		// closer gives the last real sample a duration and is not emitted.
		if err := frag.WritePacket(av.Packet{Idx: idx, Time: pkt.Time + dur}); err != nil {
			return nil, err
		}
	}
	part, err := frag.Fragment()
	if err != nil {
		return nil, err
	}
	b := stripBox(part.Bytes, "styp")
	putFragmentSeq(b, uint32(seq+1))
	return b, nil
}

func stripBox(b []byte, kind string) []byte {
	if len(b) < 8 || string(b[4:8]) != kind {
		return b
	}
	n := int(binary.BigEndian.Uint32(b[:4]))
	if n < 8 || n > len(b) {
		return b
	}
	return b[n:]
}

func putFragmentSeq(b []byte, seq uint32) {
	rest := b
	for len(rest) >= 16 {
		n := int(binary.BigEndian.Uint32(rest[:4]))
		if n < 8 || n > len(rest) {
			return
		}
		switch string(rest[4:8]) {
		case "mfhd":
			binary.BigEndian.PutUint32(rest[12:16], seq)
			return
		case "moof":
			rest = rest[8:n]
		default:
			rest = rest[n:]
		}
	}
}
