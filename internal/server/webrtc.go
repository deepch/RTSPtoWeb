package server

// webrtc.go is taken from RTSPtoWebRTC internal/server/media.go and the
// WebRTC part of internal/server/server.go (github.com/deepch/RTSPtoWebRTC
// 46e6452): Forward and updateCodecs (UpdateCodec on new SPS/PPS), the
// Muxer interface over vdk format/webrtcv4, connect (answer without
// waiting for the whole ICE gathering), serve (subscribe only once the
// peer is connected, so an always-on channel starts from its cached GOP,
// issue #565) and the max_viewers count. H.265 is sent only when the offer
// has it; webrtcv4 decides that.
//
// The adaptation: the route and form of master, POST
// /stream/{uuid}/channel/{channel}/webrtc with the base64 SDP offer in the
// form field "data" and the base64 SDP answer as the body; a channel of
// internal/streams instead of a relay.Stream of one hub; the viewer also
// stops when the channel stops (Channel.Done); errors in the envelope.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	webrtc "github.com/deepch/vdk/format/webrtcv4"
	"github.com/pion/ice/v4"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// WebRTCOptions configure the WebRTC players. The ICE servers, candidates
// and port range come from the config.
type WebRTCOptions struct {
	// ICEUDPMux and ICETCPMux, when set, carry every peer on one shared
	// port (config webrtc_port, see ListenICE).
	ICEUDPMux ice.UDPMux
	ICETCPMux ice.TCPMux
	// NoPacketTimeout closes a viewer that got nothing for this long, e.g.
	// while the camera cannot be reached. Default 30s.
	NoPacketTimeout time.Duration
	// NewMuxer creates the WebRTC peer. Default is the vdk webrtcv4 muxer.
	NewMuxer func(webrtc.Options) Muxer
}

// Muxer is the part of the vdk webrtcv4 muxer the server uses.
type Muxer interface {
	WriteHeader(codecs []av.CodecData, sdp64 string) (string, error)
	WritePacket(av.Packet) error
	// UpdateCodec takes new SPS/PPS after the camera changed them.
	UpdateCodec(idx int8, c av.CodecData) error
	// Connected fires once media can flow; Done once the peer is gone.
	Connected() <-chan struct{}
	Done() <-chan struct{}
	Close() error
}

// ErrNoTracks means the stream has no codec a browser can play over WebRTC.
var ErrNoTracks = errors.New("no WebRTC compatible track: need H264/H265 video or PCMA, PCMU, Opus audio")

// ErrPeerGone means the WebRTC peer closed or failed.
var ErrPeerGone = errors.New("peer connection closed")

var errBadOffer = errors.New("bad SDP offer")

// Supported reports whether the vdk WebRTC muxer can send this codec.
// AAC, MJPEG and others need transcoding, which is out of scope. H.265
// plays only in browsers that offer it; the muxer skips it for the others.
func Supported(c av.CodecData) bool { return webrtc.Supported(c) }

// Viewer is the stream side of a peer: the packets to send.
type Viewer interface {
	Packets() <-chan av.Packet
	Close()
}

// codecViewer also reports the stream's current codecs and a generation
// that changes with them (relay.Viewer does).
type codecViewer interface {
	Codecs() ([]av.CodecData, uint64)
}

// Forward copies packets of supported codecs from the viewer into the
// muxer until the peer goes away, the source stays silent, the tracks
// change or ctx ends. It always closes both.
func Forward(ctx context.Context, m Muxer, v Viewer, codecs []av.CodecData, timeout time.Duration) error {
	return forward(ctx, m, v, codecs, timeout, 0)
}

func forward(ctx context.Context, m Muxer, v Viewer, codecs []av.CodecData, timeout, keyTimeout time.Duration) error {
	defer v.Close()
	defer m.Close()
	codecs = limitTracks(codecs)

	cv, _ := v.(codecViewer)
	var gen uint64
	if cv != nil {
		_, gen = cv.Codecs()
	}
	// Video viewers must not be kept alive indefinitely by audio packets.
	hasVideo := false
	for _, c := range codecs {
		if Supported(c) && c.Type().IsVideo() {
			hasVideo = true
			break
		}
	}
	requireKey := hasVideo && keyTimeout > 0
	if requireKey {
		timeout = keyTimeout
	}
	silence := time.NewTimer(timeout)
	defer silence.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.Done():
			return ErrPeerGone
		case <-silence.C:
			return relay.ErrNoPackets
		case pkt := <-v.Packets():
			if cv != nil {
				if now, g := cv.Codecs(); g != gen && now != nil {
					gen = g
					now = limitTracks(now)
					if err := updateCodecs(m, codecs, now); err != nil {
						return err
					}
					codecs = now
				}
			}
			// Unsupported tracks (AAC, MJPEG) are skipped here.
			if !counted(pkt) || int(pkt.Idx) >= len(codecs) || !Supported(codecs[pkt.Idx]) {
				continue
			}
			if !hasVideo || (codecs[pkt.Idx].Type().IsVideo() && (!requireKey || pkt.IsKeyFrame)) {
				silence.Reset(timeout)
			}
			if err := m.WritePacket(pkt); err != nil {
				return fmt.Errorf("write packet: %w", err)
			}
		}
	}
}

// updateCodecs hands new parameter sets to the muxer. A different track
// layout cannot be changed on a live peer. old and now are limited to
// maxTracks, so the int8 index does not overflow.
func updateCodecs(m Muxer, old, now []av.CodecData) error {
	old, now = limitTracks(old), limitTracks(now)
	if len(old) != len(now) {
		return ErrCodecsChanged
	}
	for i, c := range now {
		if !Supported(old[i]) {
			continue
		}
		if c == nil || c.Type() != old[i].Type() {
			return ErrCodecsChanged
		}
		if err := m.UpdateCodec(int8(i), c); err != nil {
			return fmt.Errorf("%w: %w", ErrCodecsChanged, err)
		}
	}
	return nil
}

// streamWebRTC is POST /stream/{uuid}/channel/{channel}/webrtc: the form field
// "data" carries the base64 SDP offer, the body of the reply is the base64
// SDP answer, as in master.
func (s *Server) streamWebRTC(w http.ResponseWriter, r *http.Request) {
	ch, err := s.reg.Channel(r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		fail(w, r, err)
		return
	}
	offer, err := readOffer(w, r)
	if err != nil {
		fail(w, r, err)
		return
	}
	answer, err := s.connect(r.Context(), ch, offer)
	if err != nil {
		webrtcFail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte(answer))
}

// maxOfferBody limits the body of a WebRTC offer; an SDP offer is a few KB.
const maxOfferBody = 64 << 10

// readOffer reads the form field "data" from an urlencoded or multipart
// body (the master UI may send FormData). The body is limited to
// maxOfferBody, so a large upload neither fills memory nor spills to
// temporary files: over the limit is a 413, a broken form a 400.
func readOffer(w http.ResponseWriter, r *http.Request) (string, error) {
	r.Body = http.MaxBytesReader(w, r.Body, maxOfferBody)
	// ParseForm reads an urlencoded body; ParseMultipartForm a multipart
	// one, keeping its parts in memory up to the same limit.
	err := r.ParseForm()
	if err == nil {
		err = r.ParseMultipartForm(maxOfferBody)
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	var tooBig *http.MaxBytesError
	switch {
	case err == nil, errors.Is(err, http.ErrNotMultipart):
	case errors.As(err, &tooBig):
		return "", err
	default:
		return "", badRequest{err}
	}
	return r.PostFormValue("data"), nil
}

// webrtcFail answers the errors of connect in the envelope: the codes of
// the RTSPtoWebRTC sample for its own errors, the API codes for the rest.
func webrtcFail(w http.ResponseWriter, r *http.Request, err error) {
	code := 0
	switch {
	case errors.Is(err, ErrNoTracks):
		code = http.StatusUnsupportedMediaType
	case errors.Is(err, ErrTooManyViewers):
		code = http.StatusTooManyRequests
	}
	if code == 0 {
		fail(w, r, err)
		return
	}
	slog.Debug("http: webrtc refused", "path", r.URL.Path, "code", code, "err", err)
	writeJSON(w, code, message{Status: 0, Payload: err.Error()})
}

// connect negotiates WebRTC for one viewer and starts feeding it. It
// returns the base64 SDP answer.
func (s *Server) connect(ctx context.Context, ch *streams.Channel, offer64 string) (string, error) {
	return s.negotiate(ctx, ch, offer64, nil)
}
func (s *Server) negotiate(ctx context.Context, ch *streams.Channel, offer64 string, session *whepSession) (string, error) {
	if offer64 == "" {
		return "", badRequest{errBadOffer}
	}
	cctx, cancel := context.WithTimeout(ctx, s.opts.CodecTimeout)
	defer cancel()
	codecs, err := ch.Codecs(cctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			err = errCodecNotReady
		}
		return "", err
	}
	codecs = limitChannelTracks(ch, codecs) // before the int8 track indexes of the muxer
	if !hasTracks(codecs) {
		return "", ErrNoTracks
	}
	if !s.viewers.acquire(ch) {
		return "", ErrTooManyViewers
	}
	o := s.opts.WebRTC
	newMuxer := o.NewMuxer
	if newMuxer == nil {
		newMuxer = func(o webrtc.Options) Muxer { return webrtc.NewMuxer(o) }
	}
	cs := s.opts.Config.Server
	opts := webrtc.Options{
		ICEServers:    cs.ICEServers,
		ICEUsername:   cs.ICEUsername,
		ICECredential: cs.ICECredential,
		ICECandidates: cs.ICECandidates,
		PortMin:       cs.WebRTCPortMin,
		PortMax:       cs.WebRTCPortMax,
		Configure:     s.configureICE,
	}
	if session != nil {
		opts.GatherTimeout = 10 * time.Second
	}
	m := newMuxer(opts)
	answer, err := m.WriteHeader(codecs, offer64)
	if err != nil {
		m.Close()
		s.viewers.release(ch)
		// Pion errors may contain the original ICE URL.
		slog.Info("webrtc: bad SDP offer", "channel", ch.Stream()+"/"+ch.ID())
		return "", badRequest{errBadOffer}
	}
	if session != nil {
		session.peer = m
		s.whep.Store(session.id, session)
	}
	go func() {
		if session != nil {
			defer s.whep.Delete(session.id)
		}
		defer s.viewers.release(ch)
		s.serve(ch, m, codecs)
	}()
	return answer, nil
}

// hasTracks reports whether any codec can be sent over WebRTC.
func hasTracks(codecs []av.CodecData) bool {
	for _, c := range codecs {
		if Supported(c) {
			return true
		}
	}
	return false
}

// serve feeds one peer. It subscribes only once the peer is connected:
// packets sent earlier would be dropped, and an always-on channel's cached
// GOP then starts the picture at once (issue #565). The viewer stops with
// the peer or with the channel (deleted, edited, shutdown).
func (s *Server) serve(ch *streams.Channel, m Muxer, codecs []av.CodecData) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer s.clients.track(ch, "WEBRTC", cancel)()
	name := ch.Stream() + "/" + ch.ID()
	select {
	case <-ctx.Done():
		m.Close()
		return
	case <-m.Connected():
	case <-m.Done():
		m.Close()
		slog.Info("webrtc: peer did not connect", "channel", name)
		return
	case <-ch.Done():
		m.Close()
		return
	}
	v, err := ch.Subscribe()
	if err != nil {
		m.Close()
		return
	}
	go func() {
		select {
		case <-ch.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	timeout := s.opts.WebRTC.NoPacketTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	err = forward(ctx, m, v, codecs, timeout, time.Duration(ch.Config().WebRTCKeyframeSeconds)*time.Second)
	slog.Info("webrtc: viewer left", "channel", name, "err", err)
}
