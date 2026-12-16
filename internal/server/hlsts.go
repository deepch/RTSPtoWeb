package server

import (
	"bytes"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/ts"
)

// hlsTSWindow is how many finished segments the playlist keeps.
const hlsTSWindow = 6

// HLSTS is an MPEG-TS HLS playlist. Each segment is one group of pictures,
// cut at the next video key frame, muxed with vdk/format/ts.
// Playlist names are segment/{seq}/file.ts.
type HLSTS struct {
	segs   []tsSegment
	maxDur time.Duration
}

type tsSegment struct {
	seq  int
	dur  time.Duration
	data []byte
}

// CutHLSTS reads src until EOF and cuts it into MPEG-TS HLS segments.
// Packets before the first video key frame are dropped. The group of
// pictures that is still open at EOF becomes the last segment.
func CutHLSTS(src Source) (*HLSTS, error) {
	codecs, err := codecsOf(src)
	if err != nil {
		return nil, err
	}
	video := videoIndex(codecs)
	if video < 0 {
		return nil, errNoVideo
	}

	out := &HLSTS{}
	var gop []av.Packet
	var start time.Duration
	seq := 0
	flush := func(end time.Duration) error {
		if len(gop) == 0 {
			return nil
		}
		dur := end - start
		if dur <= 0 {
			dur = gop[len(gop)-1].Duration
		}
		if dur <= 0 {
			dur = time.Millisecond
		}
		data, err := muxTS(codecs, gop)
		if err != nil {
			return err
		}
		out.add(tsSegment{seq: seq, dur: dur, data: data})
		seq++
		gop = nil
		return nil
	}

	err = readAll(src, func(pkt av.Packet) error {
		if len(gop) == 0 {
			if pkt.Idx != video || !pkt.IsKeyFrame {
				return nil
			}
			start = pkt.Time
			gop = append(gop, pkt)
			return nil
		}
		if pkt.Idx == video && pkt.IsKeyFrame {
			if err := flush(pkt.Time); err != nil {
				return err
			}
			start = pkt.Time
			gop = append(gop, pkt)
			return nil
		}
		gop = append(gop, pkt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := flush(gopEnd(gop)); err != nil {
		return nil, err
	}
	if len(out.segs) == 0 {
		return nil, errNoPackets
	}
	return out, nil
}

func gopEnd(gop []av.Packet) time.Duration {
	if len(gop) == 0 {
		return 0
	}
	return gop[len(gop)-1].Time
}

func (h *HLSTS) add(seg tsSegment) {
	h.segs = append(h.segs, seg)
	if len(h.segs) > hlsTSWindow {
		h.segs = append([]tsSegment(nil), h.segs[len(h.segs)-hlsTSWindow:]...)
	}
	if seg.dur > h.maxDur {
		h.maxDur = seg.dur
	}
}

// Playlist is the media playlist. Segment names are segment/{seq}/file.ts.
func (h *HLSTS) Playlist() string {
	target := 1
	if h.maxDur > 0 {
		if s := int(math.Ceil(h.maxDur.Seconds())); s > target {
			target = s
		}
	}
	mediaSeq := 0
	if len(h.segs) > 0 {
		mediaSeq = h.segs[0].seq
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", target)
	b.WriteString("#EXT-X-VERSION:4\n")
	fmt.Fprintf(&b, "#EXT-X-MEDIA-SEQUENCE:%d\n", mediaSeq)
	for _, seg := range h.segs {
		fmt.Fprintf(&b, "#EXTINF:%.3f,\nsegment/%d/file.ts\n", seg.dur.Seconds(), seg.seq)
	}
	return b.String()
}

// Segment returns the MPEG-TS bytes of segment seq.
func (h *HLSTS) Segment(seq int) ([]byte, bool) {
	for _, seg := range h.segs {
		if seg.seq == seq {
			return seg.data, true
		}
	}
	return nil, false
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
