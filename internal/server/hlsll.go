package server

import (
	"net/http"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/hls"
)

// PartDuration is the LL-HLS partial-segment length. NewHLSLL passes it to
// the single vdk/format/hls.Muxer.
const PartDuration = 200 * time.Millisecond

// HLSLL packs a stream with one low-latency HLS muxer.
// The playlist names init.mp4, seg/{msn}.m4s, and part/{msn}.{part}.m4s.
// It does not use the legacy segment/ or fragment/ names.
type HLSLL struct {
	mux *hls.Muxer
}

// NewHLSLL creates one muxer for src's codecs. It does not read packets
// and does not register a route. WriteFrom feeds the muxer. ServeHTTP is
// the muxer's own handler, for a later HTTP stage to mount.
func NewHLSLL(src Source) (*HLSLL, error) {
	codecs, err := codecsOf(src)
	if err != nil {
		return nil, err
	}
	mux, err := hls.NewMuxer(codecs, hls.Options{PartDuration: PartDuration})
	if err != nil {
		return nil, err
	}
	return &HLSLL{mux: mux}, nil
}

// WriteFrom feeds src into the muxer until EOF.
func (h *HLSLL) WriteFrom(src Source) error {
	return readAll(src, func(pkt av.Packet) error {
		return h.mux.WritePacket(pkt)
	})
}

// ServeHTTP serves index.m3u8, init.mp4, seg/{msn}.m4s, and part/{msn}.{part}.m4s.
func (h *HLSLL) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

// Close ends the muxer.
func (h *HLSLL) Close() {
	h.mux.Close()
}
