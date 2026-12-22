package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// mseSource is a camera the test feeds packet by packet.
type mseSource struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
	done    chan struct{}
	once    sync.Once
}

func (s *mseSource) Codecs() []av.CodecData     { return s.codecs }
func (s *mseSource) Packets() <-chan *av.Packet { return s.packets }
func (s *mseSource) Signals() <-chan int        { return s.signals }
func (s *mseSource) Close()                     { s.once.Do(func() { close(s.done) }) }

// send hands packets to relay; false once the source is closed.
func (s *mseSource) send(pkts ...av.Packet) bool {
	for _, p := range pkts {
		select {
		case s.packets <- &p:
		case <-s.done:
			return false
		}
	}
	return true
}

type mseEnv struct {
	t       *testing.T
	reg     *streams.Registry
	url     string // ws://host
	sources chan *mseSource
}

// newMSEEnv serves cfgJSON over HTTP. Cameras with a fake:// URL connect
// with the codecs of f, others are refused. The timing of master is
// shortened by the timers func, which runs before the server starts.
func newMSEEnv(t *testing.T, cfgJSON string, f mseFixture, timers func()) *mseEnv {
	t.Helper()
	cfg, _, err := config.Parse([]byte(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	ping, pong, noVideo := msePingInterval, msePongTimeout, mseNoVideoTimeout
	if timers != nil {
		timers()
	}
	e := &mseEnv{t: t, sources: make(chan *mseSource, 8)}
	ctx, cancel := context.WithCancel(context.Background())
	e.reg = streams.New(ctx, streams.Options{Relay: relay.Options{
		Dial: func(rc relay.Config) (relay.Source, error) {
			if !strings.HasPrefix(rc.URL, "fake://") {
				return nil, errRefused
			}
			s := &mseSource{codecs: f.codecs, packets: make(chan *av.Packet), signals: make(chan int), done: make(chan struct{})}
			e.sources <- s
			return s, nil
		},
		RetryDelay:    10 * time.Millisecond,
		IdleTimeout:   time.Second,
		PacketTimeout: 5 * time.Second,
		CodecTimeout:  time.Second,
		Logf:          func(string, ...any) {},
	}})
	for id, s := range cfg.Streams {
		if err := e.reg.AddStream(id, s); err != nil {
			t.Fatal(err)
		}
	}
	srv := New(e.reg, Options{Config: cfg, CodecTimeout: 300 * time.Millisecond})
	// Handlers are counted, so the timers are put back only after the
	// last session read them.
	var handlers sync.WaitGroup
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlers.Add(1)
		defer handlers.Done()
		srv.ServeHTTP(w, r)
	}))
	e.url = "ws" + strings.TrimPrefix(hs.URL, "http")
	t.Cleanup(func() {
		cancel() // stops the channels, which ends the sessions
		e.reg.Wait()
		handlers.Wait()
		hs.Close()
		msePingInterval, msePongTimeout, mseNoVideoTimeout = ping, pong, noVideo
	})
	return e
}

// source waits for the camera the server connected.
func (e *mseEnv) source() *mseSource {
	e.t.Helper()
	select {
	case s := <-e.sources:
		return s
	case <-time.After(3 * time.Second):
		e.t.Fatal("the camera was not dialed")
		return nil
	}
}

// mseClient is a browser: it reads every message and counts pings.
type mseClient struct {
	conn  *websocket.Conn
	msgs  chan []byte
	err   chan error // the error that ended the reading
	pings atomic.Int32
}

// dial opens the WebSocket. With pong false the client takes pings but
// does not answer them.
func (e *mseEnv) dial(path string, pong bool) (*mseClient, *http.Response, error) {
	e.t.Helper()
	c := &mseClient{msgs: make(chan []byte, 1024), err: make(chan error, 1)}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, e.url+path, &websocket.DialOptions{
		OnPingReceived: func(context.Context, []byte) bool {
			c.pings.Add(1)
			return pong
		},
	})
	if err != nil {
		return nil, resp, err
	}
	conn.SetReadLimit(-1)
	c.conn = conn
	e.t.Cleanup(func() { conn.CloseNow() })
	go func() {
		for {
			_, b, err := conn.Read(context.Background())
			if err != nil {
				c.err <- err
				return
			}
			c.msgs <- b
		}
	}()
	return c, resp, nil
}

// next returns the next message.
func (c *mseClient) next(t *testing.T) []byte {
	t.Helper()
	select {
	case b := <-c.msgs:
		return b
	case err := <-c.err:
		t.Fatalf("closed before the next message: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("no message")
	}
	return nil
}

// closed waits for the server to close the session and returns the close
// status and reason.
func (c *mseClient) closed(t *testing.T, within time.Duration) (websocket.StatusCode, string) {
	t.Helper()
	deadline := time.After(within)
	for {
		select {
		case <-c.msgs:
		case err := <-c.err:
			var ce websocket.CloseError
			if !errors.As(err, &ce) {
				t.Fatalf("read ended with %v, not a close frame", err)
			}
			return ce.Code, ce.Reason
		case <-deadline:
			t.Fatalf("the session was not closed within %v", within)
		}
	}
}

// open fails if the session ends within d.
func (c *mseClient) open(t *testing.T, d time.Duration) {
	t.Helper()
	deadline := time.After(d)
	for {
		select {
		case <-c.msgs:
		case err := <-c.err:
			t.Fatalf("session ended: %v", err)
		case <-deadline:
			return
		}
	}
}

const mseCfg = `{"streams": {"cam": {"channels": {"0": {"url": "fake://cam"}, "1": {"url": "rtsp://down"}}}}}`

const msePath = "/stream/cam/channel/0/mse"

// TestMSEMessages: as master, the codecs message (byte 9 + the MIME codecs),
// then the init segment, then fragments, and a ping every 0.5s.
func TestMSEMessages(t *testing.T) {
	f := mseLoadFixture(t, false)
	e := newMSEEnv(t, mseCfg, f, nil)
	c, _, err := e.dial(msePath, true)
	if err != nil {
		t.Fatal(err)
	}
	src := e.source()
	start := time.Now()

	first := c.next(t)
	_, _, mime := mseTracks(f.codecs)
	if first[0] != mseMsgCodecs || string(first[1:]) != mime || !strings.HasPrefix(mime, "avc1.") {
		t.Fatalf("first message %q, want 9 + %q", first, mime)
	}
	if init := c.next(t); len(init) < 8 || string(init[4:8]) != "ftyp" {
		t.Fatalf("second message is not an init segment: %q", init[:min(len(init), 8)])
	}
	go src.send(f.packets...)
	for i := range 5 {
		frag := c.next(t)
		if len(frag) < 8 || (string(frag[4:8]) != "moof" && string(frag[4:8]) != "styp") {
			t.Fatalf("message %d is not a fragment: %q", i+3, frag[:min(len(frag), 8)])
		}
	}

	// Pings come every 0.5s.
	c.open(t, 1300*time.Millisecond-time.Since(start))
	if n := c.pings.Load(); n < 2 || n > 3 {
		t.Errorf("%d pings in 1.3s, want 2", n)
	}
}

// TestMSENoPong: a browser that does not answer pings is closed after the
// pong timeout; one that answers stays.
func TestMSENoPong(t *testing.T) {
	f := mseLoadFixture(t, false)
	e := newMSEEnv(t, mseCfg, f, func() {
		msePingInterval, msePongTimeout, mseNoVideoTimeout = 20*time.Millisecond, 300*time.Millisecond, time.Minute
	})
	good, _, err := e.dial(msePath, true)
	if err != nil {
		t.Fatal(err)
	}
	bad, _, err := e.dial(msePath, false)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	code, reason := bad.closed(t, 3*time.Second)
	if code != 4000+http.StatusRequestTimeout || reason != errMSENoPong.Error() {
		t.Errorf("closed with %d %q, want 4408 %q", code, reason, errMSENoPong)
	}
	if d := time.Since(start); d < 250*time.Millisecond {
		t.Errorf("closed after %v, before the pong timeout", d)
	}
	good.open(t, time.Second)
	if good.pings.Load() < 10 {
		t.Errorf("%d pings", good.pings.Load())
	}
}

// TestMSENoVideo: a session without video is closed after the timeout,
// even while audio comes.
func TestMSENoVideo(t *testing.T) {
	f := mseLoadFixture(t, false)
	e := newMSEEnv(t, mseCfg, f, func() { mseNoVideoTimeout = 300 * time.Millisecond })
	c, _, err := e.dial(msePath, true)
	if err != nil {
		t.Fatal(err)
	}
	src := e.source()
	go func() {
		for _, p := range f.packets {
			if p.Idx != 1 {
				continue
			}
			if !src.send(p) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
	start := time.Now()
	code, reason := c.closed(t, 3*time.Second)
	if code != 4000+http.StatusBadGateway || reason != errMSENoVideo.Error() {
		t.Errorf("closed with %d %q, want 4502 %q", code, reason, errMSENoVideo)
	}
	if d := time.Since(start); d < 250*time.Millisecond {
		t.Errorf("closed after %v, before the timeout", d)
	}
}

// TestMSEChannelStopped: deleting the channel closes its viewers (Done).
func TestMSEChannelStopped(t *testing.T) {
	f := mseLoadFixture(t, false)
	e := newMSEEnv(t, mseCfg, f, nil)
	c, _, err := e.dial(msePath, true)
	if err != nil {
		t.Fatal(err)
	}
	e.source()
	c.next(t)
	c.next(t)
	if err := e.reg.DeleteChannel("cam", "0"); err != nil {
		t.Fatal(err)
	}
	code, reason := c.closed(t, 3*time.Second)
	if code != 4000+http.StatusServiceUnavailable || reason != "stream channel not available" {
		t.Errorf("closed with %d %q, want 4503", code, reason)
	}
}

// TestMSECodecNotReady: a camera that cannot be reached closes the session
// after the codec timeout, before any message.
func TestMSECodecNotReady(t *testing.T) {
	e := newMSEEnv(t, mseCfg, mseLoadFixture(t, false), nil)
	c, _, err := e.dial("/stream/cam/channel/1/mse", true)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case b := <-c.msgs:
		t.Fatalf("got a message %q", b)
	case err := <-c.err:
		if code := websocket.CloseStatus(err); code != 4000+http.StatusServiceUnavailable {
			t.Errorf("closed with %v, want 4503", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("not closed")
	}
}

// TestMSENotFound: an unknown stream or channel is 404 in the envelope,
// without an upgrade.
func TestMSENotFound(t *testing.T) {
	e := newMSEEnv(t, mseCfg, mseLoadFixture(t, false), nil)
	for _, path := range []string{"/stream/nope/channel/0/mse", "/stream/cam/channel/9/mse"} {
		_, resp, err := e.dial(path, true)
		if err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %v, %v", path, err, resp)
		}
	}
}

// TestMSEToken: the token backend is asked with proto "WS"; a refusal is
// 401/403 before the upgrade.
func TestMSEToken(t *testing.T) {
	b := newTokenBackend(t)
	cfg := `{"server": {"token": {"enable": true, "cache_ttl": "0", "backend": "` + b.URL + `"}}, "streams": {"cam": {"channels": {"0": {"url": "fake://cam"}}}}}`
	e := newMSEEnv(t, cfg, mseLoadFixture(t, false), nil)

	c, _, err := e.dial(msePath+"?token=abc", true)
	if err != nil {
		t.Fatal(err)
	}
	if first := c.next(t); first[0] != mseMsgCodecs {
		t.Errorf("first message %q", first)
	}
	req, _, _ := b.last()
	if want := (tokenRequest{Proto: "WS", Stream: "cam", Channel: "0", Token: "abc", IP: "127.0.0.1"}); req != want {
		t.Errorf("backend got %+v, want %+v", req, want)
	}

	b.set(`{"status":"0"}`, 0)
	for _, tc := range []struct {
		query string
		code  int
	}{{"?token=abc", http.StatusForbidden}, {"", http.StatusUnauthorized}} {
		_, resp, err := e.dial(msePath+tc.query, true)
		if err == nil || resp == nil || resp.StatusCode != tc.code {
			t.Errorf("%q: %v, %v; want %d", tc.query, err, resp, tc.code)
		}
	}
}

// TestMSEOrigin: cross_origin_domains limits the WebSocket origin; an entry
// without a scheme is a bare host.
func TestMSEOrigin(t *testing.T) {
	cfg := `{"server": {"cross_origin_domains": ["example.com", "https://player.example.org"]}, "streams": {"cam": {"channels": {"0": {"url": "fake://cam"}}}}}`
	e := newMSEEnv(t, cfg, mseLoadFixture(t, false), nil)
	for _, tc := range []struct {
		origin string
		ok     bool
	}{
		{"https://example.com", true},
		{"http://example.com", true},
		{"https://player.example.org", true},
		{"https://evil.example.net", false},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		h := http.Header{"Origin": []string{tc.origin}}
		conn, resp, err := websocket.Dial(ctx, e.url+msePath, &websocket.DialOptions{HTTPHeader: h})
		cancel()
		if tc.ok && err != nil {
			t.Errorf("%s refused: %v", tc.origin, err)
		}
		if !tc.ok && (err == nil || resp == nil || resp.StatusCode != http.StatusForbidden) {
			t.Errorf("%s: %v, %v; want 403", tc.origin, err, resp)
		}
		if conn != nil {
			conn.CloseNow()
		}
	}
}

// TestMSECloseReason: the close reason is a fixed text per status, never
// the text of an internal error.
func TestMSECloseReason(t *testing.T) {
	for _, err := range []error{
		errMSENoTracks, errMSENoVideo, errMSENoPong, ErrCodecsChanged, streams.ErrStopped,
		context.DeadlineExceeded, errors.New("fmp4: secret internal detail"),
	} {
		code := mseStatus(err)
		reason, ok := mseReasons[code]
		if !ok || reason == "" || len(reason) > 123 {
			t.Errorf("%v: status %d has no reason", err, code)
		}
		if strings.Contains(reason, "fmp4") {
			t.Errorf("%v: reason %q leaks the error", err, reason)
		}
	}
}

// TestMSEMaxViewers: over max_viewers the answer is 429 in the envelope
// before the upgrade; the slot is free again once the viewer left.
func TestMSEMaxViewers(t *testing.T) {
	cfg := `{"streams": {"cam": {"channels": {"0": {"url": "fake://cam", "max_viewers": 1}}}}}`
	e := newMSEEnv(t, cfg, mseLoadFixture(t, false), nil)
	first, _, err := e.dial(msePath, true)
	if err != nil {
		t.Fatal(err)
	}
	first.next(t)

	_, resp, err := e.dial(msePath, true)
	if err == nil || resp == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("second viewer: %v, %v; want 429", err, resp)
	}
	body, _ := io.ReadAll(resp.Body)
	var m message
	if err := json.Unmarshal(body, &m); err != nil || m.Status != 0 || m.Payload != ErrTooManyViewers.Error() {
		t.Errorf("429 body %s", body)
	}

	first.conn.Close(websocket.StatusNormalClosure, "")
	eventually(t, "the slot to be released", func() bool {
		c, _, err := e.dial(msePath, true)
		if err != nil {
			return false
		}
		c.conn.CloseNow()
		return true
	})
}
