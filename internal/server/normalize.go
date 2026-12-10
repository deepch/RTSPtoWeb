package server

import (
	"time"

	"github.com/deepch/vdk/av"
)

// liveStep is the frame step used when a camera timestamp does not
// increase. format/hls uses the same step when it cannot measure one.
const liveStep = 40 * time.Millisecond

// NormalizeLive makes one packet acceptable to the live HLS muxers.
// format/hls.Muxer drops a packet whose Idx is not a codec index, and a
// packet whose time is not strictly greater than the previous one on that
// track. One video track retargets a foreign index onto that track, as MSE
// does. A timestamp that does not move is stepped forward. Packet bytes
// are left as they are, so H.265 stays.
func NormalizeLive(codecs []av.CodecData, pkt av.Packet, last *time.Duration, have *bool) av.Packet {
	pkt.Idx = retargetVideo(codecs, pkt)
	if !videoPacket(codecs, pkt.Idx) {
		return pkt
	}
	if have != nil && last != nil && *have && pkt.Time <= *last {
		step := pkt.Duration
		if step <= 0 {
			step = liveStep
		}
		pkt.Time = *last + step
	}
	if have != nil && last != nil {
		*last = pkt.Time
		*have = true
	}
	return pkt
}

func videoPacket(codecs []av.CodecData, idx int8) bool {
	i := int(idx)
	return i >= 0 && i < len(codecs) && codecs[i] != nil && codecs[i].Type().IsVideo()
}

// retargetVideo sends a foreign index to the only video track.
// A packet that already selects an audio track stays there, unless it is
// a key frame: a key frame is a picture.
func retargetVideo(codecs []av.CodecData, pkt av.Packet) int8 {
	video := int8(-1)
	count := 0
	for i, c := range codecs {
		if c != nil && c.Type().IsVideo() {
			count++
			if video < 0 {
				video = int8(i)
			}
		}
	}
	if count != 1 {
		return pkt.Idx
	}
	if pkt.Idx == video {
		return pkt.Idx
	}
	i := int(pkt.Idx)
	if i >= 0 && i < len(codecs) && codecs[i] != nil && codecs[i].Type().IsAudio() && !pkt.IsKeyFrame {
		return pkt.Idx
	}
	return video
}
