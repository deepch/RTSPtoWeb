package server

import (
	"io"
	"time"

	"github.com/deepch/vdk/format/mp4"
)

// RecordMP4 writes src to w as an MP4 file.
// duration is how much media time to keep, measured from the first packet
// that is written. Packets before the first video key frame are dropped
// when the stream has a video track. WriteTrailer appends the moov atom.
func RecordMP4(w io.WriteSeeker, src Source, duration time.Duration) error {
	if duration <= 0 {
		return errDuration
	}
	codecs, err := codecsOf(src)
	if err != nil {
		return err
	}
	video := videoIndex(codecs)
	mux := mp4.NewMuxer(w)
	if err := mux.WriteHeader(codecs); err != nil {
		return err
	}

	var start time.Duration
	started := false
	wrote := false
	for {
		pkt, err := src.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		pkt = copyPacket(pkt)
		if !started {
			if video >= 0 && (pkt.Idx != video || !pkt.IsKeyFrame) {
				continue
			}
			started = true
			start = pkt.Time
		} else if pkt.Time-start >= duration {
			break
		}
		if err := mux.WritePacket(pkt); err != nil {
			return err
		}
		wrote = true
	}
	if !wrote {
		return errNoPackets
	}
	return mux.WriteTrailer()
}
