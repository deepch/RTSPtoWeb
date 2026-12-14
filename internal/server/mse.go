// mse.go is the MSE player of master: fragmented MP4 over a WebSocket on
// GET /stream/{uuid}/channel/{channel}/mse.
//
// Taken from RTSPtoWSMP4f internal/server/media.go and server.go
// (github.com/deepch/RTSPtoWSMP4f 64d6d38): Playable, Tracks, Serve with
// vdk format/fmp4 (hvc1 for H.265, plan 1.7), sameCodecs, the WebSocket of
// github.com/coder/websocket, the origin check and the close codes
// 4000+HTTP status. The adaptation: the names carry an mse prefix, since
// the other players share the package; the viewer comes from the channel of
// internal/streams and also ends when the channel stops (Done); the timing
// of master apiHTTPMSE.go (ping every 0.5s, close after 10s without a pong
// or without video, 10s to write a message); the token backend with proto
// "WS" is the video middleware of stage 3.

package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/codec/opusparser"
	"github.com/deepch/vdk/format/fmp4"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// The timing of master. Variables, so the tests can shorten them.
var (
	// msePingInterval is how often the server pings the browser.
	msePingInterval = 500 * time.Millisecond
	// msePongTimeout closes a session whose browser does not answer a ping.
	msePongTimeout = 10 * time.Second
	// mseNoVideoTimeout closes a session that got no video for this long.
	mseNoVideoTimeout = 10 * time.Second
	// mseWriteTimeout closes a session whose browser does not take a
	// message for this long.
	mseWriteTimeout = 10 * time.Second
)

// Errors that end an MSE session.
var (
	// errMSENoTracks means the stream has no video codec MSE can play.
	errMSENoTracks = errors.New("no playable video track: need H.264 or H.265")
	// errMSENoVideo means a viewer received no video for too long.
	errMSENoVideo = errors.New("no video for the viewer")
	// errMSECodecsChanged means the camera now sends different codecs; the
	// player has to start over with a new init segment.
	errMSECodecsChanged = errors.New("stream codecs changed")
	// errMSENoPong means the browser did not answer a ping in time.
	errMSENoPong = errors.New("no pong from the browser")
)

// mseMsgCodecs is the first byte of the first WebSocket message. The rest
// is the codecs parameter of the MIME type, e.g. "avc1.64001F,mp4a.40.2".
const mseMsgCodecs = 9

// mseRoutes registers the MSE WebSocket: open, but behind the token backend
// with proto "WS", as in master.
func (s *Server) mseRoutes() {
	s.video("GET /stream/{uuid}/channel/{channel}/mse", ProtoMSE, s.mse)
}

// mse upgrades the request and streams the channel to it. Errors after the
// upgrade are sent as the close reason, so the player can show them.
func (s *Server) mse(w http.ResponseWriter, r *http.Request) {
	ch, err := s.reg.Channel(r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		fail(w, r, err)
		return
	}
	conn, err := websocket.Accept(w, r, s.mseAcceptOptions())
	if err != nil {
		return // Accept has written the HTTP error
	}
	defer conn.CloseNow()
	log := slog.With("stream", ch.Stream(), "channel", ch.ID())
	conn.SetReadLimit(4096)

	// The reader answers pings, reads pongs and notices the browser
	// leaving. It gets the request context: cancelling its context would
	// drop the connection without a close frame.
	read := conn.CloseRead(r.Context())
	// The session ends when the browser leaves, the channel stops or the
	// browser stops answering pings; the cause says which.
	ctx, cancel := context.WithCancelCause(read)
	defer cancel(nil)
	go func() {
		select {
		case <-ch.Done():
			cancel(streams.ErrStopped)
		case <-ctx.Done():
		}
	}()
	go msePing(ctx, conn, cancel, msePingInterval, msePongTimeout)

	cctx, ccancel := context.WithTimeout(ctx, s.opts.CodecTimeout)
	codecs, err := ch.Codecs(cctx)
	ccancel()
	if err != nil {
		mseCloseWith(conn, log, mseCause(ctx, err))
		return
	}
	v, err := ch.Subscribe()
	if err != nil {
		mseCloseWith(conn, log, err)
		return
	}
	var stats mseStats
	err = mseServe(ctx, mseWS{conn, mseWriteTimeout}, v, codecs, mseNoVideoTimeout, &stats)
	err = mseCause(ctx, err)
	mseCloseWith(conn, log.With("fragments", stats.Fragments, "bytes", stats.Bytes), err)
}

// msePing pings the browser every interval, as master did, and cancels the
// session when a pong does not come within timeout.
func msePing(ctx context.Context, conn *websocket.Conn, cancel context.CancelCauseFunc, interval, timeout time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		pctx, pcancel := context.WithTimeout(ctx, timeout)
		err := conn.Ping(pctx)
		pcancel()
		if err != nil {
			if ctx.Err() == nil {
				cancel(errMSENoPong)
			}
			return
		}
	}
}

// mseCause replaces a cancellation by the reason the session was
// cancelled for.
func mseCause(ctx context.Context, err error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			return cause
		}
	}
	return err
}

// mseAcceptOptions checks the Origin against cross_origin_domains, as the
// sample does with its CORS origins.
func (s *Server) mseAcceptOptions() *websocket.AcceptOptions {
	origins := s.opts.Config.Server.CrossOriginDomains
	if len(origins) == 0 || slices.Contains(origins, "*") {
		return &websocket.AcceptOptions{InsecureSkipVerify: true}
	}
	var hosts []string
	for _, o := range origins {
		// An entry without a scheme, "example.com", is a bare host.
		if !strings.Contains(o, "://") {
			if h := strings.TrimRight(o, "/"); h != "" {
				hosts = append(hosts, h)
			}
			continue
		}
		if u, err := url.Parse(o); err == nil && u.Host != "" {
			hosts = append(hosts, u.Host)
		}
	}
	return &websocket.AcceptOptions{OriginPatterns: hosts}
}

// mseCloseWith logs why the session ended and closes the WebSocket with a
// status the player understands: 1000 for a normal end, 4000+HTTP status
// for errors. The reason is a fixed text per status; the error itself,
// which may carry muxer or network details, goes only to the log.
func mseCloseWith(conn *websocket.Conn, log *slog.Logger, err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		log.Info("mse: viewer left")
		conn.Close(websocket.StatusNormalClosure, "")
		return
	}
	code := mseStatus(err)
	if code == http.StatusInternalServerError {
		log.Warn("mse: session failed", "err", err)
	} else {
		log.Info("mse: viewer closed", "code", 4000+code, "err", err)
	}
	conn.Close(websocket.StatusCode(4000+code), mseReasons[code])
}

// mseReasons are the close reasons, one per status.
var mseReasons = map[int]string{
	http.StatusUnsupportedMediaType: errMSENoTracks.Error(),
	http.StatusBadGateway:           errMSENoVideo.Error(),
	http.StatusRequestTimeout:       errMSENoPong.Error(),
	http.StatusResetContent:         errMSECodecsChanged.Error(),
	http.StatusServiceUnavailable:   "stream channel not available",
	http.StatusInternalServerError:  "internal server error",
}

func mseStatus(err error) int {
	switch {
	case errors.Is(err, errMSENoTracks):
		return http.StatusUnsupportedMediaType
	case errors.Is(err, errMSENoVideo):
		return http.StatusBadGateway
	case errors.Is(err, errMSENoPong):
		return http.StatusRequestTimeout
	case errors.Is(err, errMSECodecsChanged):
		return http.StatusResetContent
	case errors.Is(err, streams.ErrStopped), errors.Is(err, context.DeadlineExceeded):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// mseWS writes one binary WebSocket message per call.
type mseWS struct {
	c       *websocket.Conn
	timeout time.Duration
}

func (w mseWS) Write(ctx context.Context, msg []byte) error {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	return w.c.Write(ctx, websocket.MessageBinary, msg)
}

// msePlayable returns the codec in the form the fMP4 muxer writes for MSE,
// or nil. G.711 and other audio is dropped and the video plays without it.
func msePlayable(c av.CodecData) av.CodecData {
	switch c := c.(type) {
	case h264parser.CodecData, h265parser.CodecData, aacparser.CodecData, *opusparser.CodecData:
		return c
	case av.AudioCodecData:
		if c.Type() == av.OPUS {
			return opusparser.NewCodecData(c.ChannelLayout().Count())
		}
	}
	return nil
}

// mseTracks picks the codecs a browser can play: the first video track and
// the first playable audio track. It returns their indexes in codecs, the
// codecs to give the muxer and the MIME codecs parameter.
func mseTracks(codecs []av.CodecData) (keep []int, out []av.CodecData, mime string) {
	var tags []string
	audio, video := false, false
	for i, c := range codecs {
		if c == nil {
			continue
		}
		if c = msePlayable(c); c == nil {
			continue
		}
		if c.Type().IsAudio() {
			if audio {
				continue
			}
			audio = true
		} else {
			if video {
				continue
			}
			video = true
		}
		keep = append(keep, i)
		out = append(out, c)
		tags = append(tags, mseTag(c))
	}
	if !video {
		return nil, nil, ""
	}
	return keep, out, strings.Join(tags, ",")
}

func mseTag(c av.CodecData) string {
	if _, ok := c.(*opusparser.CodecData); ok {
		return "opus"
	}
	if t, ok := c.(interface{ Tag() string }); ok {
		return t.Tag()
	}
	return ""
}

// mseConn is the browser side: one binary WebSocket message per call.
type mseConn interface {
	Write(ctx context.Context, msg []byte) error
}

// mseViewer is the stream side of a session: the packets to send.
type mseViewer interface {
	Packets() <-chan av.Packet
	Close()
}

// mseCodecViewer also reports the stream's current codecs and a generation
// that changes with them (relay.Viewer does).
type mseCodecViewer interface {
	Codecs() ([]av.CodecData, uint64)
}

// mseStats counts what a session sent.
type mseStats struct {
	Bytes     int64
	Fragments int64
}

// mseServe sends the codecs message, the init segment and then one fMP4
// fragment per video frame until the browser leaves, the source sends no
// video for timeout, the codecs change or ctx ends. It always closes the
// viewer.
func mseServe(ctx context.Context, conn mseConn, v mseViewer, codecs []av.CodecData, timeout time.Duration, st *mseStats) error {
	defer v.Close()
	if st == nil {
		st = &mseStats{}
	}
	// The codecs and their generation are read together from the viewer,
	// after it subscribed: a change between the codec wait and Subscribe
	// would otherwise go out in the init segment unnoticed. The codecs
	// argument is what the source had when the caller waited for it.
	cv, _ := v.(mseCodecViewer)
	var gen uint64
	if cv != nil {
		if now, g := cv.Codecs(); now != nil {
			codecs, gen = now, g
		}
	}
	keep, sub, mime := mseTracks(codecs)
	if len(keep) == 0 {
		return errMSENoTracks
	}
	idx := map[int8]int8{} // source track -> fMP4 track
	videoIdx := int8(-1)
	for n, i := range keep {
		idx[int8(i)] = int8(n)
		if sub[n].Type().IsVideo() {
			videoIdx = int8(i)
		}
	}
	frag, err := fmp4.NewMovie(sub)
	if err != nil {
		return fmt.Errorf("fmp4: %w", err)
	}
	send := func(b []byte) error {
		if err := conn.Write(ctx, b); err != nil {
			return err
		}
		st.Bytes += int64(len(b))
		return nil
	}
	if err := send(append([]byte{mseMsgCodecs}, mime...)); err != nil {
		return err
	}
	_, _, init := frag.MovieHeader()
	if err := send(init); err != nil {
		return err
	}

	var (
		started   bool
		base      time.Duration // source time of the first key frame
		haveVideo bool
		last      = map[int8]time.Duration{}
	)
	noVideo := time.NewTimer(timeout)
	defer noVideo.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-noVideo.C:
			return errMSENoVideo
		case pkt := <-v.Packets():
			// Master closed a session without video; audio alone does
			// not keep it open.
			if pkt.Idx == videoIdx {
				noVideo.Reset(timeout)
			}
			if cv != nil {
				if now, g := cv.Codecs(); g != gen && now != nil {
					// A reconnect sets the codecs again; only a real
					// change needs a new init segment.
					if !mseSameCodecs(codecs, now) {
						return errMSECodecsChanged
					}
					gen = g
				}
			}
			n, ok := idx[pkt.Idx]
			if !ok {
				continue
			}
			if !started {
				// MSE needs a key frame first; audio before it is dropped.
				if pkt.Idx != videoIdx || !pkt.IsKeyFrame {
					continue
				}
				started, base = true, pkt.Time
			}
			pkt.Time -= base
			// Timestamps must increase per track or the fragment
			// durations underflow.
			if t, seen := last[pkt.Idx]; pkt.Time < 0 || (seen && pkt.Time <= t) {
				continue
			}
			last[pkt.Idx] = pkt.Time
			pkt.Idx = n
			if err := frag.WritePacket(pkt); err != nil {
				return fmt.Errorf("fmp4: %w", err)
			}
			if sub[n].Type().IsAudio() {
				continue
			}
			// The fragmenter keeps the newest packet back to learn the
			// previous one's duration, so this flushes the frame before.
			if haveVideo {
				f, err := frag.Fragment()
				if err != nil {
					return fmt.Errorf("fmp4: %w", err)
				}
				if len(f.Bytes) > 0 {
					if err := send(f.Bytes); err != nil {
						return err
					}
					st.Fragments++
				}
			}
			haveVideo = true
		}
	}
}

// mseSameCodecs reports whether a reconnected camera sends the same tracks
// with the same parameter sets.
func mseSameCodecs(a, b []av.CodecData) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == nil || b[i] == nil || a[i].Type() != b[i].Type() {
			return false
		}
		switch x := a[i].(type) {
		case h264parser.CodecData:
			if !bytes.Equal(x.AVCDecoderConfRecordBytes(), b[i].(h264parser.CodecData).AVCDecoderConfRecordBytes()) {
				return false
			}
		case h265parser.CodecData:
			if !bytes.Equal(x.AVCDecoderConfRecordBytes(), b[i].(h265parser.CodecData).AVCDecoderConfRecordBytes()) {
				return false
			}
		case aacparser.CodecData:
			if !bytes.Equal(x.MPEG4AudioConfigBytes(), b[i].(aacparser.CodecData).MPEG4AudioConfigBytes()) {
				return false
			}
		}
	}
	return true
}
