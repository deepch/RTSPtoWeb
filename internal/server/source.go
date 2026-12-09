// Package server cuts one stream into the containers RTSPtoWeb plays.
//
// HLS-TS segments on video key frames through vdk/format/ts. MSE writes a
// WebSocket with vdk/format/fmp4, one fragment per video frame. Low-latency
// HLS uses one vdk/format/hls muxer, and only while a viewer is attached.
// MP4 recording uses vdk/format/mp4. HTTP routes, the catalog, and the RTSP
// client are other stages: this package does not import them.
package server

import (
	"io"

	"github.com/deepch/vdk/av"
)

// Source is the packets of one stream.
//
// Codecs is stable for the life of the source. Next returns the next packet
// in decode order. Data is valid only until the following Next call. io.EOF
// ends the stream.
type Source interface {
	Codecs() ([]av.CodecData, error)
	Next() (av.Packet, error)
}

func codecsOf(src Source) ([]av.CodecData, error) {
	if src == nil {
		return nil, errNilSource
	}
	codecs, err := src.Codecs()
	if err != nil {
		return nil, err
	}
	if len(codecs) == 0 {
		return nil, errNoCodecs
	}
	return codecs, nil
}

func videoIndex(codecs []av.CodecData) int8 {
	for i, c := range codecs {
		if c != nil && c.Type().IsVideo() {
			return int8(i)
		}
	}
	return -1
}

// copyPacket owns Data. The next Source.Next call may reuse the buffer.
func copyPacket(pkt av.Packet) av.Packet {
	pkt.Data = append([]byte(nil), pkt.Data...)
	return pkt
}

func readAll(src Source, fn func(av.Packet) error) error {
	for {
		pkt, err := src.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if err = fn(copyPacket(pkt)); err != nil {
			return err
		}
	}
}
