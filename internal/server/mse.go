package server

import (
	"net/http"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/mse"
)

// WriteMSE upgrades w to a WebSocket and writes src with vdk/format/mse.
// WriteHeader sends the text codec string and the binary fMP4 init segment.
// WritePacket sends binary fMP4 fragments. The caller matches the request;
// this package does not register a route.
func WriteMSE(w http.ResponseWriter, r *http.Request, src Source) error {
	codecs, err := codecsOf(src)
	if err != nil {
		return err
	}
	mux, err := mse.NewMuxer(r, w)
	if err != nil {
		return err
	}
	defer mux.WriteTrailer()
	if err := mux.WriteHeader(codecs); err != nil {
		return err
	}
	return readAll(src, func(pkt av.Packet) error {
		return mux.WritePacket(videoPacket(codecs, pkt))
	})
}

// videoPacket keeps a lone video track's samples on index 0.
// format/mp4f drops a packet whose Idx is outside the codec slice, and then
// the websocket stays on the init segment. An in-range audio packet is left
// alone so the muxer can skip it.
func videoPacket(codecs []av.CodecData, pkt av.Packet) av.Packet {
	if len(codecs) != 1 || codecs[0] == nil || !codecs[0].Type().IsVideo() || pkt.Idx == 0 {
		return pkt
	}
	pkt.Idx = 0
	return pkt
}
