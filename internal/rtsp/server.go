// Package rtsp is an RTSP/1.0 server for one stream channel.
//
// The URL path is /{uuid}/{channel}. A token may be passed as the query
// parameter token. Media is interleaved RTP over TCP. Any other transport
// is rejected with 461. DESCRIBE builds SDP from av.CodecData, and PLAY
// writes RTP from av.Packet.
//
// Source is the only stream dependency. This package does not import the
// catalog and it does not attach itself to the old process. HTTP, MSE, HLS,
// and the UI are out of scope here.
package rtsp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"

	"github.com/deepch/vdk/av"
)

// Server serves RTSP.
// Source is required. A nil Authorizer allows every request.
type Server struct {
	Source     Source
	Authorizer Authorizer
	// Addr is the TCP address for ListenAndServe. Empty listens on :554.
	Addr string
}

// ListenAndServe listens on Addr and serves RTSP.
func (s *Server) ListenAndServe() error {
	addr := s.Addr
	if addr == "" {
		addr = ":554"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("rtsp: listen %s: %w", addr, err)
	}
	defer ln.Close()
	return s.Serve(ln)
}

// Serve accepts connections until the listener fails.
func (s *Server) Serve(ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			return err
		}
		go s.ServeConn(conn)
	}
}

// ServeConn handles one RTSP connection.
// It returns nil when the client closes the connection or after TEARDOWN.
func (s *Server) ServeConn(conn net.Conn) error {
	if s == nil || s.Source == nil {
		return errors.New("rtsp: nil source")
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	remote := ""
	if addr := conn.RemoteAddr(); addr != nil {
		remote = addr.String()
	}
	c := &clientConn{srv: s, conn: conn, ctx: ctx, remote: remote}
	reader := bufio.NewReader(conn)
	for {
		req, err := readRequest(reader)
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrClosedPipe) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		if err := c.handle(req); err != nil {
			if errors.Is(err, errStop) {
				return nil
			}
			return err
		}
	}
}

// errStop ends the connection after a final response has been written.
var errStop = errors.New("rtsp: stop")

type clientConn struct {
	srv    *Server
	conn   net.Conn
	ctx    context.Context
	remote string

	writeMu    sync.Mutex
	playing    bool
	playCancel context.CancelFunc
	closeOnce  sync.Once

	session string
	stream  string
	channel string
	tracks  []streamTrack
	sdp     []byte
	loaded  bool
}

func (c *clientConn) handle(req request) error {
	if req.bad != "" {
		return c.reply(req, statusBadRequest, nil, nil)
	}
	if req.proto != "RTSP/1.0" {
		return c.reply(req, statusVersion, nil, nil)
	}
	switch req.method {
	case "OPTIONS":
		return c.options(req)
	case "DESCRIBE":
		return c.describe(req)
	case "SETUP":
		return c.setup(req)
	case "PLAY":
		return c.play(req)
	case "TEARDOWN":
		return c.teardown(req)
	default:
		return c.reply(req, statusNotImplemented, nil, nil)
	}
}

func (c *clientConn) options(req request) error {
	if !req.star {
		if err := c.gate(req); err != nil {
			return err
		}
	}
	return c.reply(req, statusOK, []rtspHeader{{"Public", publicMethods}}, nil)
}

func (c *clientConn) describe(req request) error {
	if err := c.gate(req); err != nil {
		return err
	}
	hdr := []rtspHeader{
		{"Content-Type", "application/sdp"},
		{"Content-Base", contentBase(req.uri)},
	}
	return c.reply(req, statusOK, hdr, c.sdp)
}

func (c *clientConn) setup(req request) error {
	if c.isPlaying() {
		return c.reply(req, statusInvalidState, nil, nil)
	}
	if err := c.gate(req); err != nil {
		return err
	}
	if !c.sessionMatches(req) {
		return c.reply(req, statusSessionNotFound, nil, nil)
	}
	channel, kind := parseInterleaved(headerValue(req.header, "Transport"))
	if kind == interleavedAbsent || kind == interleavedBad {
		return c.reply(req, statusUnsupportedTransport, nil, nil)
	}
	idx := req.track
	if idx < 0 {
		idx = c.nextTrack()
	}
	if idx < 0 || idx >= len(c.tracks) || !c.tracks[idx].supported {
		return c.reply(req, statusNotImplemented, nil, nil)
	}
	if kind == interleavedAuto {
		channel = c.tracks[idx].channel
		if c.channelUsed(channel, idx) {
			channel = c.freeChannel()
		}
	}
	if channel < 0 || c.channelUsed(channel, idx) {
		return c.reply(req, statusUnsupportedTransport, nil, nil)
	}
	c.tracks[idx].channel = channel
	c.tracks[idx].ready = true
	if c.session == "" {
		c.session = newSession()
	}
	hdr := []rtspHeader{
		{"Transport", fmt.Sprintf("RTP/AVP/TCP;unicast;interleaved=%d-%d", channel, channel+1)},
		{"Session", c.session},
	}
	return c.reply(req, statusOK, hdr, nil)
}

func (c *clientConn) play(req request) error {
	if err := c.gate(req); err != nil {
		return err
	}
	if !c.sessionMatches(req) {
		return c.reply(req, statusSessionNotFound, nil, nil)
	}
	if !c.anyReady() {
		return c.reply(req, statusInvalidState, nil, nil)
	}
	if c.isPlaying() {
		return c.reply(req, statusOK, []rtspHeader{{"Session", c.session}, {"Range", "npt=0.000-"}}, nil)
	}

	playCtx, playCancel := context.WithCancel(c.ctx)
	packets, err := c.srv.Source.Packets(playCtx, req.stream, req.channel)
	if err != nil || packets == nil {
		playCancel()
		if err != nil && errors.Is(err, ErrNotFound) {
			return c.refuse(req, statusNotFound)
		}
		return c.refuse(req, statusInternal)
	}

	c.writeMu.Lock()
	err = writeRTSP(c.conn, statusOK, req.cseq, []rtspHeader{
		{"Session", c.session},
		{"Range", "npt=0.000-"},
	}, nil)
	if err != nil {
		c.writeMu.Unlock()
		playCancel()
		return err
	}
	c.playing = true
	c.playCancel = playCancel
	tracks := append([]streamTrack(nil), c.tracks...)
	c.writeMu.Unlock()

	go c.playLoop(playCtx, packets, tracks)
	return nil
}

func (c *clientConn) teardown(req request) error {
	if !req.star && (req.stream == "" || req.channel == "") {
		return c.reply(req, statusBadRequest, nil, nil)
	}
	if req.stream != "" && c.srv.Authorizer != nil {
		ok, err := c.srv.Authorizer.Authorize(req.stream, req.channel, req.token, c.remote)
		if err != nil {
			return c.refuse(req, statusInternal)
		}
		if !ok {
			return c.refuse(req, statusUnauthorized)
		}
	}
	if !c.sessionMatches(req) {
		return c.reply(req, statusSessionNotFound, nil, nil)
	}

	c.writeMu.Lock()
	c.playing = false
	if c.playCancel != nil {
		c.playCancel()
		c.playCancel = nil
	}
	var hdr []rtspHeader
	if c.session != "" {
		hdr = []rtspHeader{{"Session", c.session}}
	}
	err := writeRTSP(c.conn, statusOK, req.cseq, hdr, nil)
	c.writeMu.Unlock()
	if err != nil {
		return err
	}
	return errStop
}

// gate checks the path, the token, and that the stream has codecs.
// A non-nil return is either a response already written (errStop) or a write error.
func (c *clientConn) gate(req request) error {
	if req.stream == "" || req.channel == "" {
		return c.refuse(req, statusBadRequest)
	}
	if c.srv.Authorizer != nil {
		ok, err := c.srv.Authorizer.Authorize(req.stream, req.channel, req.token, c.remote)
		if err != nil {
			return c.refuse(req, statusInternal)
		}
		if !ok {
			return c.refuse(req, statusUnauthorized)
		}
	}
	return c.load(req)
}

func (c *clientConn) load(req request) error {
	if c.loaded && c.stream == req.stream && c.channel == req.channel {
		return nil
	}
	codecs, err := c.srv.Source.Codecs(c.ctx, req.stream, req.channel)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return c.refuse(req, statusNotFound)
		}
		return c.refuse(req, statusInternal)
	}
	if len(codecs) == 0 {
		return c.refuse(req, statusNotFound)
	}
	tracks, sdp := buildSDP(codecs)
	if !anySupported(tracks) {
		return c.refuse(req, statusNotImplemented)
	}
	c.stream = req.stream
	c.channel = req.channel
	c.tracks = tracks
	c.sdp = sdp
	c.loaded = true
	return nil
}

func (c *clientConn) reply(req request, status int, hdr []rtspHeader, body []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return writeRTSP(c.conn, status, req.cseq, hdr, body)
}

func (c *clientConn) refuse(req request, status int) error {
	if err := c.reply(req, status, nil, nil); err != nil {
		return err
	}
	return errStop
}

func (c *clientConn) sessionMatches(req request) bool {
	got := sessionID(headerValue(req.header, "Session"))
	if got == "" || c.session == "" {
		return true
	}
	return got == c.session
}

func (c *clientConn) isPlaying() bool {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.playing
}

func (c *clientConn) nextTrack() int {
	for i, tr := range c.tracks {
		if tr.supported && !tr.ready {
			return i
		}
	}
	return -1
}

func (c *clientConn) anyReady() bool {
	for _, tr := range c.tracks {
		if tr.ready {
			return true
		}
	}
	return false
}

func (c *clientConn) channelUsed(channel, self int) bool {
	for i, tr := range c.tracks {
		if i != self && tr.ready && (tr.channel == channel || tr.channel+1 == channel) {
			return true
		}
	}
	return false
}

func (c *clientConn) freeChannel() int {
	for ch := 0; ch <= 254; ch += 2 {
		if !c.channelUsed(ch, -1) {
			return ch
		}
	}
	return -1
}

func (c *clientConn) playLoop(ctx context.Context, packets <-chan av.Packet, tracks []streamTrack) {
	seq := make([]uint16, len(tracks))
	for i := range seq {
		seq[i] = uint16(randomUint32())
	}
	for {
		select {
		case <-ctx.Done():
			return
		case pkt, ok := <-packets:
			if !ok || ctx.Err() != nil {
				return
			}
			if err := c.sendPacket(tracks, seq, pkt); err != nil {
				if !errors.Is(err, errStop) {
					c.close()
				}
				return
			}
		}
	}
}

func (c *clientConn) sendPacket(tracks []streamTrack, seq []uint16, pkt av.Packet) error {
	idx := int(pkt.Idx)
	if idx < 0 || idx >= len(tracks) {
		return nil
	}
	tr := tracks[idx]
	if !tr.ready || !tr.supported {
		return nil
	}
	ts := rtpTimestamp(pkt.Time+pkt.CompositionTime, tr.clock)
	var frames [][]byte
	switch tr.codec.Type() {
	case av.H264:
		frames = packetizeH264(pkt.Data, tr.payload, &seq[idx], ts, tr.ssrc)
	case av.H265:
		frames = packetizeH265(pkt.Data, tr.payload, &seq[idx], ts, tr.ssrc)
	case av.AAC:
		frames = packetizeAAC(pkt.Data, tr.payload, &seq[idx], ts, tr.ssrc)
	default:
		frames = packetizeRaw(pkt.Data, tr.payload, &seq[idx], ts, tr.ssrc)
	}
	for _, frame := range frames {
		if err := c.writeInterleaved(tr.channel, frame); err != nil {
			return err
		}
	}
	return nil
}

// writeInterleaved writes one '$' channel length RTP frame.
// The write lock keeps the four-byte header attached to its RTP packet.
func (c *clientConn) writeInterleaved(channel int, rtp []byte) error {
	if len(rtp) > 65535 {
		return errors.New("rtsp: rtp packet too large")
	}
	frame := make([]byte, 4+len(rtp))
	frame[0] = '$'
	frame[1] = byte(channel)
	frame[2] = byte(len(rtp) >> 8)
	frame[3] = byte(len(rtp))
	copy(frame[4:], rtp)

	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !c.playing {
		return errStop
	}
	_, err := c.conn.Write(frame)
	return err
}

func (c *clientConn) close() {
	c.closeOnce.Do(func() {
		c.conn.Close()
	})
}
