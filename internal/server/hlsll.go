package server

import (
	"net/http"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/format/hls"
)

// PartDuration is the LL-HLS partial-segment length. The single
// vdk/format/hls.Muxer is created with this value.
const PartDuration = 200 * time.Millisecond

// HLSLL packs a stream with one low-latency HLS muxer.
// The playlist names init.mp4, seg/{msn}.m4s, and part/{msn}.{part}.m4s.
// It does not use the legacy segment/ or fragment/ names.
//
// The muxer is created on the first viewer and dropped when the last viewer
// leaves. With no viewer, packets are discarded and no muxer is allocated.
// Issue 415: an idle HLS muxer still muxes every stream.
type HLSLL struct {
	mu      sync.Mutex
	codecs  []av.CodecData
	mux     *hls.Muxer
	viewers int
}

// NewHLSLL reads src's codecs and does not create a muxer. It does not read
// packets and does not register a route. AddViewer creates the muxer.
// WriteFrom feeds it. ServeHTTP is the muxer's own handler, for a later
// HTTP stage to mount.
func NewHLSLL(src Source) (*HLSLL, error) {
	codecs, err := codecsOf(src)
	if err != nil {
		return nil, err
	}
	if videoIndex(codecs) < 0 {
		return nil, errNoVideo
	}
	return &HLSLL{codecs: append([]av.CodecData(nil), codecs...)}, nil
}

// AddViewer counts one viewer. The first viewer creates the single muxer.
func (h *HLSLL) AddViewer() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mux == nil {
		mux, err := hls.NewMuxer(h.codecs, hls.Options{PartDuration: PartDuration})
		if err != nil {
			return err
		}
		h.mux = mux
	}
	h.viewers++
	return nil
}

// RemoveViewer drops one viewer. The last viewer closes and drops the muxer.
func (h *HLSLL) RemoveViewer() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.viewers == 0 {
		return
	}
	h.viewers--
	if h.viewers == 0 && h.mux != nil {
		h.mux.Close()
		h.mux = nil
	}
}

// Ready reports whether a viewer still has a muxer.
func (h *HLSLL) Ready() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.mux != nil
}

// WriteFrom feeds src into the muxer until EOF.
// Packets that arrive with no viewer are discarded.
// A foreign index and a timestamp that does not increase are rewritten
// first. The muxer would otherwise drop them and leave the playlist on
// the first part.
func (h *HLSLL) WriteFrom(src Source) error {
	var last time.Duration
	var have bool
	return readAll(src, func(pkt av.Packet) error {
		h.mu.Lock()
		mux := h.mux
		h.mu.Unlock()
		if mux == nil {
			return nil
		}
		pkt = NormalizeLive(h.codecs, pkt, &last, &have)
		return mux.WritePacket(pkt)
	})
}

// ServeHTTP serves index.m3u8, init.mp4, seg/{msn}.m4s, and part/{msn}.{part}.m4s.
// With no viewer it answers 404.
func (h *HLSLL) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	mux := h.mux
	h.mu.Unlock()
	if mux == nil {
		http.NotFound(w, r)
		return
	}
	mux.ServeHTTP(w, r)
}

// Close drops the muxer and any viewers.
func (h *HLSLL) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.mux != nil {
		h.mux.Close()
		h.mux = nil
	}
	h.viewers = 0
}
