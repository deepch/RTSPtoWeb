// hls.go serves a channel as HLS and Low-Latency HLS with fragmented MP4
// segments from vdk format/hls (refactor plan, stage 4c).
//
// The session is taken from RTSPtoHLS and RTSPtoHLSLL
// internal/server/session.go (github.com/deepch/RTSPtoHLS 820c824,
// github.com/deepch/RTSPtoHLSLL 8b87ec9; the two files are the same): one
// session per channel starts with the first request, stops after
// IdleTimeout without requests (issue #415) or NoPacketTimeout without
// packets, and restarts with a new init segment when the codecs change.
// The handler follows their server.go media and statusOf, and vdk
// example/relay-to-hls. The adaptation: the session reads a channel of
// internal/streams (its relay.Hub) instead of a relay.Stream and also ends
// when the channel stops (Channel.Done); one set of sessions uses the
// plain HLS options (the master route /hls/, fMP4 instead of MPEG-TS,
// owner decision 2) and one the LL-HLS options (/hlsll/).
//
// From master (plan 1.4.1): a playlist request without _HLS_msn waits up
// to 40s for the classic startup window (see playlistReady) or one segment
// (LL-HLS), and is answered 503 otherwise. Blocking LL-HLS reloads with
// _HLS_msn and _HLS_part are answered by vdk, which waits for exactly the
// requested segment or part. Every file, the segments and parts included,
// is behind the token backend (proto HLS), so with the token on every URI
// of a playlist answer gets the ?token= of the request.
package server

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/hls"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// HLSOptions configure HLS and LL-HLS. Zero values take the defaults.
type HLSOptions struct {
	// HLS are the segment settings of .../hls/live/. Default: 2s
	// segments, 6 in the playlist (RTSPtoHLS).
	HLS hls.Options
	// LL are the settings of .../hlsll/live/. Default: 1s segments,
	// 200ms parts, 6 segments (RTSPtoHLSLL).
	LL hls.Options
	// IdleTimeout stops packaging a channel nobody has requested anything
	// of for this long. Default 30s.
	IdleTimeout time.Duration
	// NoPacketTimeout ends a session whose camera sent nothing for this
	// long; the next request starts again. Default 30s.
	NoPacketTimeout time.Duration
	// PlaylistWait is how long the first playlist waits for its segments,
	// 40s as in master.
	PlaylistWait time.Duration
	// PlaylistPoll is how often the playlist is checked meanwhile, 1s as
	// in master.
	PlaylistPoll time.Duration
}

// The segments a playlist must hold before it is answered: 5 for HLS as
// in master, one complete segment for LL-HLS (plan 1.4.1).
const (
	hlsMinSegments   = 5
	hlsLLMinSegments = 1
)

// hlsState are the HLS and LL-HLS sessions of the server.
type hlsState struct {
	plain, ll *sessions
	opts      HLSOptions
}

// hlsRoutes registers the HLS routes of master. The file names after
// live/ are those vdk format/hls writes into the playlist.
func (s *Server) hlsRoutes() {
	o := s.opts.HLS
	if o.HLS.SegmentDuration <= 0 {
		o.HLS.SegmentDuration = 2 * time.Second
	}
	if o.HLS.Segments <= 0 {
		o.HLS.Segments = 6
	}
	o.HLS.PartDuration = 0
	if o.LL.SegmentDuration <= 0 {
		o.LL.SegmentDuration = time.Second
	}
	if o.LL.PartDuration <= 0 {
		o.LL.PartDuration = 200 * time.Millisecond
	}
	if o.LL.Segments <= 0 {
		o.LL.Segments = 6
	}
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = 30 * time.Second
	}
	if o.NoPacketTimeout <= 0 {
		o.NoPacketTimeout = 30 * time.Second
	}
	if o.PlaylistWait <= 0 {
		o.PlaylistWait = 40 * time.Second
	}
	if o.PlaylistPoll <= 0 {
		o.PlaylistPoll = time.Second
	}
	s.hls = hlsState{
		plain: newSessions(o.HLS, s.opts.CodecTimeout, o.IdleTimeout, o.NoPacketTimeout),
		ll:    newSessions(o.LL, s.opts.CodecTimeout, o.IdleTimeout, o.NoPacketTimeout),
		opts:  o,
	}
	s.api("POST /stream/{uuid}/channel/{channel}/hls/end", s.sameSite(s.endHLS))
	s.video("GET /stream/{uuid}/channel/{channel}/hls/live/{file...}", ProtoHLS, s.hlsMedia(s.hls.plain, min(hlsMinSegments, o.HLS.Segments)))
	s.video("GET /stream/{uuid}/channel/{channel}/hlsll/live/{file...}", ProtoHLS, s.hlsMedia(s.hls.ll, hlsLLMinSegments))
}

// hlsMedia serves index.m3u8, init.mp4 and the segments and parts of a
// channel (RTSPtoHLS server.go media).
func (s *Server) hlsMedia(ss *sessions, minSegments int) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ch, err := s.reg.Channel(r.PathValue("uuid"), r.PathValue("channel"))
		if err != nil {
			fail(w, r, err)
			return
		}
		file := r.PathValue("file")
		if file == "index.m3u8" && (ss == s.hls.plain || !r.URL.Query().Has("_HLS_msn")) {
			s.hlsPlaylist(w, r, ss, ch, minSegments)
			return
		}
		m, err := ss.muxer(r.Context(), ch)
		if err != nil {
			hlsFail(w, r, err)
			return
		}
		r2 := r.Clone(r.Context())
		r2.URL.Path = "/" + file
		if file == "index.m3u8" && s.opts.Config.Server.Token.Enable {
			rec := &bufferedResponse{header: http.Header{}, code: http.StatusOK}
			m.ServeHTTP(rec, r2)
			s.playlistToken(rec, r)
			rec.copyTo(w)
			return
		}
		if file != "index.m3u8" {
			w = liveMediaWriter{w}
		}
		m.ServeHTTP(w, r2)
	}
}

// A codec change replaces the muxer and reuses init.mp4 and numbered
// media URLs. Override the muxer's cache lifetime before committing the
// response so a player retry cannot mix files from different muxers.
type liveMediaWriter struct{ http.ResponseWriter }

func (w liveMediaWriter) WriteHeader(code int) {
	w.Header().Set("Cache-Control", "no-store")
	w.ResponseWriter.WriteHeader(code)
}

func (w liveMediaWriter) Write(data []byte) (int, error) {
	w.Header().Set("Cache-Control", "no-store")
	return w.ResponseWriter.Write(data)
}

// uriAttr is a URI attribute of a playlist tag (EXT-X-MAP, EXT-X-PART,
// EXT-X-PRELOAD-HINT).
var uriAttr = regexp.MustCompile(`URI="([^"]*)"`)

// playlistToken adds token= of the request to every URI of a playlist
// answer when the token backend is on, after "?" or, when the URI already
// has a query, after "&". vdk writes relative URIs without
// the query, and every file is behind the token, so a player would get
// 401 on init.mp4, the segments and the parts.
func (s *Server) playlistToken(rec *bufferedResponse, r *http.Request) {
	token := r.URL.Query().Get("token")
	if !s.opts.Config.Server.Token.Enable || token == "" || rec.code != http.StatusOK {
		return
	}
	q := "token=" + url.QueryEscape(token)
	add := func(uri string) string {
		if strings.Contains(uri, "?") {
			return uri + "&" + q
		}
		return uri + "?" + q
	}
	lines := strings.Split(rec.body.String(), "\n")
	for i, l := range lines {
		switch {
		case l == "":
		case strings.HasPrefix(l, "#"):
			lines[i] = uriAttr.ReplaceAllStringFunc(l, func(a string) string {
				uri := strings.TrimSuffix(strings.TrimPrefix(a, `URI="`), `"`)
				return `URI="` + add(uri) + `"`
			})
		default:
			lines[i] = add(l)
		}
	}
	rec.body.Reset()
	rec.body.WriteString(strings.Join(lines, "\n"))
}

// A long keyframe interval can make five complete segments take longer
// than the playlist deadline. Accept the equivalent amount of media once
// two segments are available. LL-HLS still needs one complete segment.
func playlistReady(body []byte, count int, target time.Duration) bool {
	segments := bytes.Count(body, []byte("#EXTINF:"))
	if segments >= count {
		return true
	}
	if segments < 2 {
		return false
	}
	var seconds float64
	for line := range bytes.Lines(body) {
		value, found := bytes.CutPrefix(line, []byte("#EXTINF:"))
		if !found {
			continue
		}
		duration, _, _ := bytes.Cut(value, []byte(","))
		n, err := strconv.ParseFloat(string(duration), 64)
		if err != nil || n <= 0 {
			return false
		}
		seconds += n
	}
	return seconds >= float64(count)*target.Seconds()
}

// hlsPlaylist polls for a complete startup window until PlaylistWait expires.
func (s *Server) hlsPlaylist(w http.ResponseWriter, r *http.Request, ss *sessions, ch *streams.Channel, minSegments int) {
	ctx, cancel := context.WithTimeout(r.Context(), s.hls.opts.PlaylistWait)
	defer cancel()
	r2 := r.Clone(ctx)
	r2.URL.Path = "/index.m3u8"
	for {
		m, err := ss.muxer(ctx, ch)
		if err != nil {
			if r.Context().Err() == nil && ctx.Err() != nil {
				err = errPlaylistNotReady
			}
			hlsFail(w, r, err)
			return
		}
		rec := &bufferedResponse{header: http.Header{}, code: http.StatusOK}
		ended := ss.finished(ch, m)
		if ended {
			r2.URL.RawQuery = ""
		}
		m.ServeHTTP(rec, r2)
		if ended && rec.code == http.StatusOK {
			rec.header.Del("Content-Length")
			if !bytes.HasSuffix(rec.body.Bytes(), []byte("\n")) {
				rec.body.WriteByte(10)
			}
			rec.body.WriteString("#EXT-X-ENDLIST\n")
		}
		if rec.code == http.StatusOK && playlistReady(rec.body.Bytes(), minSegments, ss.opts.SegmentDuration) {
			s.playlistToken(rec, r)
			rec.copyTo(w)
			return
		}
		select {
		case <-ctx.Done():
			if r.Context().Err() != nil {
				return // the player left
			}
			hlsFail(w, r, errPlaylistNotReady)
			return
		case <-time.After(s.hls.opts.PlaylistPoll):
		}
	}
}

// errHLSClosed is the answer to a request that comes after Close.
var errHLSClosed = errors.New("hls is shutting down")

// errPlaylistNotReady is the answer when the playlist did not fill in
// PlaylistWait.
var errPlaylistNotReady = errors.New("playlist not ready")

// hlsFail answers a session error in the envelope with the code of
// RTSPtoHLS statusOf.
func hlsFail(w http.ResponseWriter, r *http.Request, err error) {
	code := hlsStatusOf(err)
	slog.Debug("http: hls", "path", r.URL.Path, "code", code, "err", err)
	writeJSON(w, code, message{Status: 0, Payload: err.Error()})
}

func hlsStatusOf(err error) int {
	switch {
	case errors.Is(err, hls.ErrNoVideo):
		return http.StatusUnsupportedMediaType
	case errors.Is(err, relay.ErrNoPackets):
		// the camera is connected but silent
		return http.StatusBadGateway
	case errors.Is(err, relay.ErrNotReady), errors.Is(err, streams.ErrStopped), errors.Is(err, errPlaylistNotReady),
		errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, errHLSClosed):
		return http.StatusServiceUnavailable
	}
	return http.StatusInternalServerError
}

// bufferedResponse holds an answer of the muxer until it is known to be
// the one to send.
type bufferedResponse struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (b *bufferedResponse) Header() http.Header         { return b.header }
func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }
func (b *bufferedResponse) WriteHeader(code int)        { b.code = code }

func (b *bufferedResponse) copyTo(w http.ResponseWriter) {
	for k, v := range b.header {
		w.Header()[k] = v
	}
	w.WriteHeader(b.code)
	w.Write(b.body.Bytes())
}

// What follows is RTSPtoHLS internal/server/session.go with the channel
// in place of the relay.Stream.

// session packages one channel as HLS while players fetch it. It
// subscribes to the channel when the first request comes and stops when
// nobody has asked for anything for idleTimeout.
type session struct {
	name   string
	ch     *streams.Channel
	opts   hls.Options
	idle   time.Duration
	silent time.Duration // no packets for this long ends the session
	// codecTimeout bounds the wait for the codecs (Options.CodecTimeout).
	codecTimeout time.Duration

	mu         sync.Mutex
	muxer      *hls.Muxer
	err        error // why the last start failed
	failedAt   time.Time
	ready      chan struct{} // closed when muxer or err is set
	lastAccess time.Time
	running    bool

	// gone is closed when the session leaves the map, which ends its
	// watcher of the channel.
	gone   chan struct{}
	finish chan struct{}
	ended  bool
}

// sessions holds the sessions by channel. A channel that is edited is a
// new *streams.Channel, so it gets a new session.
type sessions struct {
	// ctx ends every session and watcher of the set; stop cancels it.
	ctx    context.Context
	cancel context.CancelFunc
	opts   hls.Options
	codec  time.Duration
	idle   time.Duration
	silent time.Duration

	mu   sync.Mutex
	byCh map[*streams.Channel]*session
	wg   sync.WaitGroup
}

// remove drops s from the map if it is still the session of ch. Caller
// holds ss.mu.
func (ss *sessions) remove(ch *streams.Channel, s *session) {
	if ss.byCh[ch] == s {
		delete(ss.byCh, ch)
		close(s.gone)
	}
}

func newSessions(opts hls.Options, codec, idle, silent time.Duration) *sessions {
	ctx, cancel := context.WithCancel(context.Background())
	return &sessions{ctx: ctx, cancel: cancel, opts: opts, codec: codec, idle: idle, silent: silent, byCh: map[*streams.Channel]*session{}}
}

// muxer returns the running muxer of the channel, starting the session if
// needed and waiting until the first codecs are known.
func (ss *sessions) muxer(ctx context.Context, ch *streams.Channel) (*hls.Muxer, error) {
	ss.mu.Lock()
	// After stop no session starts: a request that outlived a timed-out
	// HTTP Shutdown must not call wg.Add while stop waits.
	if ss.ctx.Err() != nil {
		ss.mu.Unlock()
		return nil, errHLSClosed
	}
	s, ok := ss.byCh[ch]
	if !ok {
		s = &session{name: ch.Stream() + "/" + ch.ID(), ch: ch, opts: ss.opts, codecTimeout: ss.codec, idle: ss.idle, silent: ss.silent, gone: make(chan struct{})}
		ss.byCh[ch] = s
		// A failed session stays in the map for failCache; when its
		// channel stops it is dropped, so a deleted channel is not kept.
		// The watcher ends as well when the session leaves the map.
		ss.wg.Add(1)
		go func() {
			defer ss.wg.Done()
			select {
			case <-ch.Done():
			case <-ss.ctx.Done():
			case <-s.gone:
				return
			}
			ss.mu.Lock()
			ss.remove(ch, s)
			ss.mu.Unlock()
		}()
	}
	s.mu.Lock()
	s.lastAccess = time.Now()
	// A camera that just failed is not dialed again for every request of
	// the player; the error is repeated for a few seconds.
	if !s.running && s.err != nil && time.Since(s.failedAt) < failCache {
		err := s.err
		s.mu.Unlock()
		ss.mu.Unlock()
		return nil, err
	}
	if !s.running {
		s.running = true
		s.ready = make(chan struct{})
		s.muxer, s.err = nil, nil
		ss.wg.Add(1)
		go func() {
			defer ss.wg.Done()
			s.run(ss.ctx)
			ss.mu.Lock()
			s.mu.Lock()
			stopped := ch.Done()
			select {
			case <-stopped:
				// the channel is gone: forget it, failed or not
				ss.remove(ch, s)
			default:
				if !s.running && s.err == nil {
					ss.remove(ch, s)
				}
			}
			s.mu.Unlock()
			ss.mu.Unlock()
		}()
	}
	ready := s.ready
	s.mu.Unlock()
	ss.mu.Unlock()

	for {
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		s.mu.Lock()
		m, err, next := s.muxer, s.err, s.ready
		s.mu.Unlock()
		if m != nil || err != nil {
			return m, err
		}
		if next == ready {
			// closed without a muxer or an error: run always sets one
			return nil, context.Canceled
		}
		// The codecs changed between the two locks: run replaced the
		// muxer and its ready; wait for the new one.
		ready = next
	}
}

// count returns the number of running sessions.
func (ss *sessions) count() int {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	n := 0
	for _, s := range ss.byCh {
		s.mu.Lock()
		if s.running {
			n++
		}
		s.mu.Unlock()
	}
	return n
}

// stop ends every session and watcher of the set and waits for them.
// cancel runs under mu, where muxer checks ctx before wg.Add, so no Add
// can follow the Wait.
func (ss *sessions) stop() {
	ss.mu.Lock()
	ss.cancel()
	ss.mu.Unlock()
	ss.wg.Wait()
}

// Close stops the HLS and LL-HLS sessions and waits for their goroutines.
// Call it after the HTTP server has shut down.
func (s *Server) Close() {
	s.hls.plain.stop()
	s.hls.ll.stop()
}

// run feeds the channel into a muxer until the session is idle, the
// channel fails or stops, or ctx ends. A codec change restarts the muxer.
func (s *session) run(ctx context.Context) {
	defer func() {
		s.mu.Lock()
		s.running = false
		if s.muxer != nil {
			s.muxer.Close()
		}
		select {
		case <-s.ready:
		default:
			if s.err == nil {
				s.err = context.Canceled
			}
			close(s.ready)
		}
		s.mu.Unlock()
	}()
	for {
		err := s.feed(ctx)
		if errors.Is(err, ErrCodecsChanged) {
			slog.Info("hls: codecs changed, new session", "channel", s.name)
			s.mu.Lock()
			s.muxer.Close()
			s.muxer = nil
			s.ready = make(chan struct{})
			s.mu.Unlock()
			continue
		}
		slog.Info("hls: session ended", "channel", s.name, "err", err)
		return
	}
}

func (s *session) idleFor() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Since(s.lastAccess)
}

// testHookSubscribe, when set by a test, runs in feed between the wait
// for the codecs and Subscribe.
var testHookSubscribe func(*streams.Channel)

func (s *session) feed(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, s.codecTimeout)
	codecs, err := s.ch.Codecs(cctx)
	cancel()
	if err != nil {
		s.fail(err)
		return err
	}
	if testHookSubscribe != nil {
		testHookSubscribe(s.ch)
	}
	v, err := s.ch.Subscribe()
	if err != nil {
		s.fail(err)
		return err
	}
	defer func() {
		if v != nil {
			v.Close()
		}
	}()
	// The codecs may have changed between Codecs and Subscribe: the
	// muxer takes the codecs of the same generation it then watches.
	now, gen := v.Codecs()
	if now != nil {
		codecs = now
	}
	// The vdk HLS muxer indexes tracks with int8.
	codecs = limitChannelTracks(s.ch, codecs)
	m, err := hls.NewMuxer(codecs, s.opts)
	if err != nil {
		s.fail(err)
		return err
	}
	s.mu.Lock()
	s.muxer = m
	s.finish = make(chan struct{})
	s.ended = false
	close(s.ready)
	s.mu.Unlock()

	check := time.NewTicker(time.Second)
	defer check.Stop()
	silence := time.NewTimer(s.silent)
	defer silence.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.ch.Done():
			return streams.ErrStopped
		case <-s.finish:
			// Release the source subscription but keep completed segments readable.
			v.Close()
			v = nil
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-s.ch.Done():
				return streams.ErrStopped
			case <-time.After(s.idle):
				return nil
			}
		case <-check.C:
			if s.idleFor() > s.idle {
				return errors.New("no requests")
			}
		case <-silence.C:
			return relay.ErrNoPackets
		case pkt := <-v.Packets():
			// Serialize finalization with the last packet and codec change.
			s.mu.Lock()
			if s.ended {
				s.mu.Unlock()
				continue
			}
			silence.Reset(s.silent)
			if now, g := v.Codecs(); g != gen && now != nil {
				if !sameCodecs(codecs, limitTracks(now)) {
					s.mu.Unlock()
					return ErrCodecsChanged
				}
				gen = g
			}
			if !counted(pkt) {
				s.mu.Unlock()
				continue
			}
			err := m.WritePacket(pkt)
			s.mu.Unlock()
			if err != nil {
				return err
			}
		}
	}
}

// failCache is how long a failed start is answered from memory.
const failCache = 5 * time.Second

func (s *session) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err, s.failedAt = err, time.Now()
	close(s.ready)
}

// endHLS freezes the last complete window without deleting the channel.
func (s *Server) endHLS(w http.ResponseWriter, r *http.Request) {
	ch, err := s.reg.Channel(r.PathValue("uuid"), r.PathValue("channel"))
	if err != nil {
		fail(w, r, err)
		return
	}
	ss := s.hls.plain
	ss.mu.Lock()
	session := ss.byCh[ch]
	ss.mu.Unlock()
	if session == nil {
		fail(w, r, errNotFound)
		return
	}
	session.mu.Lock()
	if !session.running || session.muxer == nil {
		session.mu.Unlock()
		fail(w, r, errNotFound)
		return
	}
	req := r.Clone(r.Context())
	req.Method = http.MethodGet
	req.URL.Path = "/index.m3u8"
	req.URL.RawQuery = ""
	rec := &bufferedResponse{header: http.Header{}, code: http.StatusOK}
	session.muxer.ServeHTTP(rec, req)
	if rec.code != 200 || !playlistReady(rec.body.Bytes(), min(hlsMinSegments, ss.opts.Segments), ss.opts.SegmentDuration) {
		session.mu.Unlock()
		hlsFail(w, r, errPlaylistNotReady)
		return
	}
	if !session.ended {
		session.ended = true
		close(session.finish)
	}
	session.mu.Unlock()
	ok(w, success)
}

func (ss *sessions) finished(ch *streams.Channel, m *hls.Muxer) bool {
	ss.mu.Lock()
	session := ss.byCh[ch]
	ss.mu.Unlock()
	if session == nil {
		return false
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.muxer == m && session.ended
}
