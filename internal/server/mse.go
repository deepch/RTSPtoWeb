package server

import (
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/fmp4"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// WriteMSE upgrades w to a WebSocket and writes src as fMP4.
// The first message is the text codec string from the fMP4 tracks.
// The next message is the binary init segment. Each later message is one
// binary fragment for one accepted video frame, including the key frame
// that starts the stream. The caller matches the request; this package
// does not register a route.
func WriteMSE(w http.ResponseWriter, r *http.Request, src Source) error {
	codecs, err := codecsOf(src)
	if err != nil {
		return err
	}
	keep, sub, mime := mseTracks(codecs)
	if len(keep) == 0 {
		return errNoVideo
	}
	conn, _, _, err := ws.UpgradeHTTP(r, w)
	if err != nil {
		return err
	}
	defer conn.Close()
	// A closed browser should unblock the writer, but this reader must not
	// close the socket until a fragment has been written.
	var wrote atomic.Bool
	go readClient(conn, &wrote)

	frag, err := fmp4.NewMovie(sub)
	if err != nil {
		return err
	}
	if err := wsutil.WriteServerText(conn, []byte(mime)); err != nil {
		return err
	}
	_, _, init := frag.MovieHeader()
	if err := wsutil.WriteServerBinary(conn, init); err != nil {
		return err
	}

	idx := map[int8]int8{}
	videoSrc := int8(-1)
	for n, i := range keep {
		idx[int8(i)] = int8(n)
		if sub[n].Type().IsVideo() {
			videoSrc = int8(i)
		}
	}
	loneVideo := len(sub) == 1 && sub[0].Type().IsVideo()
	var (
		started bool
		base    time.Duration
		last    = map[int8]time.Duration{}
		audio   []av.Packet
		seq     uint32
	)
	return readAll(src, func(pkt av.Packet) error {
		srcIdx := pkt.Idx
		n, ok := idx[srcIdx]
		if !ok && loneVideo {
			// One video track: a packet tagged with another index is still
			// that picture. format/fmp4 would otherwise skip it.
			srcIdx = videoSrc
			n = 0
			ok = true
		}
		if !ok {
			return nil
		}
		if !started {
			if srcIdx != videoSrc || !pkt.IsKeyFrame {
				return nil
			}
			started = true
			base = pkt.Time
		}
		pkt.Time -= base
		// A repeated timestamp is still a sample. Dropping it, or holding
		// the key frame until a strictly later one, leaves the socket on init.
		if pkt.Time < 0 {
			return nil
		}
		if t, seen := last[srcIdx]; seen && pkt.Time < t {
			return nil
		}
		last[srcIdx] = pkt.Time
		pkt.Idx = n
		if sub[n].Type().IsAudio() {
			audio = append(audio, pkt)
			return nil
		}
		part, err := closeFragment(sub, pkt, audio, seq+1, seq == 0)
		if err != nil {
			return err
		}
		audio = nil
		seq++
		if len(part) == 0 {
			return nil
		}
		if err := wsutil.WriteServerBinary(conn, part); err != nil {
			return err
		}
		wrote.Store(true)
		return nil
	})
}

// readClient reads each client frame to the end. NextReader only returns
// the frame header; leaving the payload unread makes the next call fail
// and used to close the socket before the fragment was written.
func readClient(conn net.Conn, wrote *atomic.Bool) {
	defer func() {
		if wrote.Load() {
			conn.Close()
		}
	}()
	for {
		_, rd, err := wsutil.NextReader(conn, ws.StateServerSide)
		if err != nil {
			return
		}
		if _, err = io.Copy(io.Discard, rd); err != nil {
			return
		}
	}
}

// closeFragment emits pkt now. format/fmp4 times a sample from the next
// packet and holds that packet, so the duration packet is not a frame:
// its timestamp is pkt.Time plus pkt.Duration, and it is discarded.
func closeFragment(streams []av.CodecData, video av.Packet, audio []av.Packet, seq uint32, first bool) ([]byte, error) {
	frag, err := fmp4.NewMovie(streams)
	if err != nil {
		return nil, err
	}
	if err := writeTimed(frag, audio); err != nil {
		return nil, err
	}
	if err := writeTimed(frag, []av.Packet{video}); err != nil {
		return nil, err
	}
	part, err := frag.Fragment()
	if err != nil {
		return nil, err
	}
	b := part.Bytes
	if len(b) == 0 {
		return nil, nil
	}
	if !first {
		b = stripStyp(b)
	}
	putSeq(b, seq)
	return b, nil
}

// writeTimed queues pkts and one extra packet so the last sample can be
// closed from its own duration. The extra packet stays in the fragmenter.
func writeTimed(frag *fmp4.MovieFragmenter, pkts []av.Packet) error {
	if len(pkts) == 0 {
		return nil
	}
	for _, pkt := range pkts {
		if err := frag.WritePacket(pkt); err != nil {
			return err
		}
	}
	last := pkts[len(pkts)-1]
	dur := last.Duration
	if dur < 0 {
		dur = 0
	}
	return frag.WritePacket(av.Packet{Idx: last.Idx, Time: last.Time + dur})
}

func stripStyp(b []byte) []byte {
	if len(b) < 8 {
		return b
	}
	n := int(binary.BigEndian.Uint32(b[:4]))
	if n < 8 || n > len(b) || string(b[4:8]) != "styp" {
		return b
	}
	return b[n:]
}

func putSeq(b []byte, seq uint32) {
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

// mseTracks keeps the first video track and the first playable audio track.
// The returned indexes point into codecs. mime is the fMP4 codec string.
func mseTracks(codecs []av.CodecData) (keep []int, out []av.CodecData, mime string) {
	var tags []string
	audio, video := false, false
	for i, c := range codecs {
		if !msePlayable(c) {
			continue
		}
		if c.Type().IsAudio() {
			if audio {
				continue
			}
			audio = true
		} else {
			if video {
				continue
			}
			video = true
		}
		keep = append(keep, i)
		out = append(out, c)
		tags = append(tags, mseTag(c))
	}
	if !video {
		return nil, nil, ""
	}
	mime = tags[0]
	for _, tag := range tags[1:] {
		mime += "," + tag
	}
	return keep, out, mime
}

func msePlayable(c av.CodecData) bool {
	if c == nil {
		return false
	}
	switch c.Type() {
	case av.H264, av.H265, av.AAC, av.OPUS:
		return true
	default:
		return false
	}
}

func mseTag(c av.CodecData) string {
	if c.Type() == av.OPUS {
		return "opus"
	}
	if t, ok := c.(interface{ Tag() string }); ok {
		return t.Tag()
	}
	return ""
}
