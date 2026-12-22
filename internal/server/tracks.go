package server

import (
	"log/slog"
	"sync"

	"github.com/deepch/vdk/av"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// maxTracks is how many source tracks the players and save/mp4 count. The
// muxers index tracks with int8 (av.Packet.Idx, the WebRTC and HLS track
// maps), so a camera announcing more than 127 tracks would overflow it.
// No camera needs more than a few; tracks from index maxTracks on are
// ignored, and their packets dropped. Every int8 conversion of a track
// index comes after limitTracks.
const maxTracks = 16

// limitTracks returns the counted tracks of codecs: the first maxTracks.
func limitTracks(codecs []av.CodecData) []av.CodecData {
	if len(codecs) > maxTracks {
		return codecs[:maxTracks:maxTracks]
	}
	return codecs
}

// counted reports whether a packet belongs to one of the counted tracks.
func counted(pkt av.Packet) bool { return pkt.Idx >= 0 && int(pkt.Idx) < maxTracks }

// tooManyTracks remembers the channels already logged, so a camera with
// too many tracks gives one log line per channel, not one per viewer.
var tooManyTracks sync.Map // "stream/channel" -> struct{}

// limitChannelTracks is limitTracks for the codecs of ch, with the log line.
func limitChannelTracks(ch *streams.Channel, codecs []av.CodecData) []av.CodecData {
	if len(codecs) > maxTracks {
		if _, logged := tooManyTracks.LoadOrStore(ch.Stream()+"/"+ch.ID(), struct{}{}); !logged {
			slog.Warn("channel has too many tracks, the extra ones are ignored",
				"stream", ch.Stream(), "channel", ch.ID(), "tracks", len(codecs), "max", maxTracks)
		}
	}
	return limitTracks(codecs)
}
