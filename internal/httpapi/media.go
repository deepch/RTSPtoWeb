package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/webrtcv4"
)

func (s *Server) hlsMaster(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "HLS") {
		return
	}
	run, err := s.mediaSession(r.PathValue("uuid"), r.PathValue("channel"), false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	body := run.master()
	if body == "" {
		http.Error(w, "playlist not ready", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, body)
}

func (s *Server) hlsPlaylist(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "HLS") {
		return
	}
	run, err := s.mediaSession(r.PathValue("uuid"), r.PathValue("channel"), true)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	stop := s.keep(run, ctx)
	defer stop()
	if !run.waitPlaylist(ctx) {
		http.Error(w, "playlist not ready", http.StatusServiceUnavailable)
		return
	}
	s.note("ts", r.PathValue("uuid"), r.PathValue("channel"))
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, run.playlist())
}

func (s *Server) hlsInit(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "HLS") {
		return
	}
	run, err := s.mediaSession(r.PathValue("uuid"), r.PathValue("channel"), false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	if run.mp == nil {
		http.NotFound(w, r)
		return
	}
	s.note("ts", r.PathValue("uuid"), r.PathValue("channel"))
	w.Header().Set("Content-Type", "video/mp4")
	_, _ = w.Write(run.mp.initSegment())
}

func (s *Server) hlsSegment(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "HLS") {
		return
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	run, err := s.mediaSession(r.PathValue("uuid"), r.PathValue("channel"), false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	if run.ts == nil {
		http.NotFound(w, r)
		return
	}
	data, ok := run.ts.segment(seq)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.note("ts", r.PathValue("uuid"), r.PathValue("channel"))
	w.Header().Set("Content-Type", "video/MP2T")
	_, _ = w.Write(data)
}

func (s *Server) hlsFMP4Segment(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "HLS") {
		return
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	run, err := s.mediaSession(r.PathValue("uuid"), r.PathValue("channel"), false)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	if run.mp == nil {
		http.NotFound(w, r)
		return
	}
	data, ok := run.mp.segment(seq)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.note("ts", r.PathValue("uuid"), r.PathValue("channel"))
	w.Header().Set("Content-Type", "video/mp4")
	_, _ = w.Write(data)
}

func (s *Server) hlsll(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "HLS") {
		return
	}
	h, err := s.llSession(r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	rest := r.PathValue("rest")
	u := *r.URL
	u.Path = "/" + rest
	r2 := r.Clone(r.Context())
	r2.URL = &u
	h.ServeHTTP(w, r2)
	s.note("ll", r.PathValue("uuid"), r.PathValue("channel"))
}

func (s *Server) mse(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "WS") {
		return
	}
	ctx, cancel := context.WithCancel(s.root)
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	defer cancel()
	src, done, err := s.openMSE(ctx, r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	defer done()
	if err := server.WriteMSE(w, r, src); err != nil && r.Context().Err() == nil {
		return
	}
}

func (s *Server) webrtc(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "WebRTC") {
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, 0, err.Error())
		return
	}
	ctx, cancel := context.WithCancel(s.root)
	src, done, err := s.open(ctx, r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		cancel()
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	codecs, err := codecsPassed(src)
	if err != nil {
		done()
		cancel()
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	mux := webrtcv4.NewMuxer(s.webrtcOptions())
	answer, err := mux.WriteHeader(codecs, r.PostForm.Get("data"))
	if err != nil {
		done()
		cancel()
		_ = mux.Close()
		writeJSON(w, http.StatusBadRequest, 0, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = io.WriteString(w, answer)
	go func() {
		defer cancel()
		defer done()
		defer mux.Close()
		feed(ctx, src, mux)
	}()
	go func() {
		select {
		case <-mux.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
}

func feed(ctx context.Context, src server.Source, mux *webrtcv4.Muxer) {
	for {
		if ctx.Err() != nil {
			return
		}
		pkt, err := src.Next()
		if err != nil {
			return
		}
		if err := mux.WritePacket(pkt); err != nil {
			return
		}
	}
}

func (s *Server) saveMP4(w http.ResponseWriter, r *http.Request) {
	if !s.allowStream(w, r, "save") {
		return
	}
	dur, err := time.ParseDuration(r.PathValue("duration"))
	if err != nil || dur <= 0 {
		writeJSON(w, http.StatusBadRequest, 0, "duration must be positive")
		return
	}
	ctx, cancel := context.WithCancel(s.root)
	stop := context.AfterFunc(r.Context(), cancel)
	defer stop()
	defer cancel()
	src, done, err := s.open(ctx, r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	defer done()
	var buf seekBuffer
	if err := server.RecordMP4(&buf, src, dur); err != nil {
		writeJSON(w, http.StatusInternalServerError, 0, err.Error())
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Disposition", `attachment; filename="fragment.mp4"`)
	_, _ = w.Write(buf.Bytes())
}

func (s *Server) webrtcOptions() webrtcv4.Options {
	srv := s.cat.Config().Server
	o := webrtcv4.Options{
		ICEServers:    srv.ICEServers,
		ICEUsername:   srv.ICEUsername,
		ICECredential: srv.ICECredential,
		ICECandidates: srv.ICECandidates,
	}
	// webrtcv4 applies a UDP range only when max is greater than min.
	// A single webrtc_port needs an ICE UDP mux, which is a pion type.
	// Importing pion here would add a direct module requirement.
	// min/max are passed through. An equal pair is left for the library.
	if srv.WebRTCPortMin != nil {
		o.PortMin = *srv.WebRTCPortMin
	}
	if srv.WebRTCPortMax != nil {
		o.PortMax = *srv.WebRTCPortMax
	}
	if srv.WebRTCPort != nil {
		o.PortMin = *srv.WebRTCPort
		o.PortMax = *srv.WebRTCPort
	}
	if s.gather != 0 {
		o.GatherTimeout = s.gather
	}
	return o
}

// openMSE feeds MSE from a direct RTSP dial.
// The catalog viewer starts at the next key frame on an on-demand stream,
// so the websocket can sit on the init segment for a whole GOP. The dial's
// packets are not held. format/fmp4 then sends one fragment per video frame.
func (s *Server) openMSE(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
	if err := s.root.Err(); err != nil {
		return nil, nil, err
	}
	if s.openFn != nil {
		return s.openFn(ctx, streamID, channelID)
	}
	ch, ok := s.cat.Config().Streams[streamID].Channels[channelID]
	if !ok || ch.URL == "" {
		return nil, nil, errNoStream
	}
	type dialed struct {
		src relay.Source
		err error
	}
	ready := make(chan dialed, 1)
	go func() {
		src, err := relay.DialRTSP(relay.Config{
			URL:          ch.URL,
			DisableAudio: !ch.Audio,
			Debug:        ch.Debug,
			UDP:          ch.UDP,
			InsecureTLS:  ch.InsecureSkipVerify,
		})
		ready <- dialed{src, err}
	}()
	var got dialed
	select {
	case <-ctx.Done():
		go func() {
			d := <-ready
			if d.src != nil {
				d.src.Close()
			}
		}()
		return nil, nil, ctx.Err()
	case got = <-ready:
	}
	if got.err != nil {
		return nil, nil, got.err
	}
	src := &dialSource{
		ctx:     ctx,
		codecs:  append([]av.CodecData(nil), got.src.Codecs()...),
		pkts:    got.src.Packets(),
		signals: got.src.Signals(),
	}
	return src, got.src.Close, nil
}

func (s *Server) open(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
	if err := s.root.Err(); err != nil {
		return nil, nil, err
	}
	if s.openFn != nil {
		return s.openFn(ctx, streamID, channelID)
	}
	st, ok := s.cat.Relay(streamID, channelID)
	if !ok {
		return nil, nil, errNoStream
	}
	codecs, err := st.Codecs(ctx)
	if err != nil {
		return nil, nil, err
	}
	viewer := st.Subscribe()
	src := &relaySource{
		ctx:    ctx,
		codecs: append([]av.CodecData(nil), codecs...),
		pkts:   viewer.Packets(),
	}
	return src, viewer.Close, nil
}

var errNoStream = errors.New("stream not found")

type relaySource struct {
	ctx    context.Context
	codecs []av.CodecData
	pkts   <-chan av.Packet
}

func (s *relaySource) Codecs() ([]av.CodecData, error) {
	return append([]av.CodecData(nil), s.codecs...), nil
}

func (s *relaySource) Next() (av.Packet, error) {
	select {
	case <-s.ctx.Done():
		return av.Packet{}, io.EOF
	case pkt, ok := <-s.pkts:
		if !ok {
			return av.Packet{}, io.EOF
		}
		return pkt, nil
	}
}

// dialSource is one RTSP session opened for MSE. Packet.Idx is the codec
// index from that session. The channel is not closed when the camera drops;
// SignalStop ends the read.
type dialSource struct {
	ctx     context.Context
	codecs  []av.CodecData
	pkts    <-chan *av.Packet
	signals <-chan int
}

func (s *dialSource) Codecs() ([]av.CodecData, error) {
	return append([]av.CodecData(nil), s.codecs...), nil
}

func (s *dialSource) Next() (av.Packet, error) {
	for {
		select {
		case <-s.ctx.Done():
			return av.Packet{}, io.EOF
		case sig := <-s.signals:
			if sig == relay.SignalStop {
				return av.Packet{}, io.EOF
			}
		case pkt, ok := <-s.pkts:
			if !ok || pkt == nil {
				return av.Packet{}, io.EOF
			}
			return *pkt, nil
		}
	}
}

// seekBuffer is an io.WriteSeeker over a byte slice.
// format/mp4 seeks back to write the moov atom.
type seekBuffer struct {
	b []byte
	o int
}

func (m *seekBuffer) Write(p []byte) (int, error) {
	end := m.o + len(p)
	if end > len(m.b) {
		grown := make([]byte, end)
		copy(grown, m.b)
		m.b = grown
	}
	copy(m.b[m.o:], p)
	m.o += len(p)
	return len(p), nil
}

func (m *seekBuffer) Seek(offset int64, whence int) (int64, error) {
	var n int64
	switch whence {
	case io.SeekStart:
		n = offset
	case io.SeekCurrent:
		n = int64(m.o) + offset
	case io.SeekEnd:
		n = int64(len(m.b)) + offset
	default:
		return 0, errors.New("seek")
	}
	if n < 0 {
		return 0, errors.New("seek")
	}
	m.o = int(n)
	return n, nil
}

func (m *seekBuffer) Bytes() []byte {
	return m.b
}
