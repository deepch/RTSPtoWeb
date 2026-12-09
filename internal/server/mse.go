package server

import (
	"net/http"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/fmp4"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// WriteMSE upgrades w to a WebSocket and writes src as fMP4.
// The first message is the text codec string from the fMP4 tracks.
// The next message is the binary init segment. Each later message is one
// binary fragment for one video frame after the first key frame.
// The caller matches the request; this package does not register a route.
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
	// Read the client so a closed browser unblocks the writer.
	go func() {
		defer conn.Close()
		for {
			if _, _, err := wsutil.NextReader(conn, ws.StateServerSide); err != nil {
				return
			}
		}
	}()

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
		started   bool
		base      time.Duration
		haveVideo bool
		last      = map[int8]time.Duration{}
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
		if t, seen := last[srcIdx]; pkt.Time < 0 || (seen && pkt.Time <= t) {
			return nil
		}
		last[srcIdx] = pkt.Time
		pkt.Idx = n
		if err := frag.WritePacket(pkt); err != nil {
			return err
		}
		if sub[n].Type().IsAudio() {
			return nil
		}
		// The fragmenter holds the newest packet to time the previous one,
		// so the first video frame is sent when the next one arrives.
		if !haveVideo {
			haveVideo = true
			return nil
		}
		part, err := frag.Fragment()
		if err != nil {
			return err
		}
		if len(part.Bytes) == 0 {
			return nil
		}
		return wsutil.WriteServerBinary(conn, part.Bytes)
	})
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
