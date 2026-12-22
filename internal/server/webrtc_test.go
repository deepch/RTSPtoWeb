package server

// The Forward, receiver and max_viewers tests are taken from RTSPtoWebRTC
// internal/server/server_test.go (github.com/deepch/RTSPtoWebRTC 46e6452),
// moved to the channel route of master.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	webrtc "github.com/deepch/vdk/format/webrtcv4"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

func h264(t testing.TB) av.CodecData {
	t.Helper()
	c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func aac(t testing.TB) av.CodecData {
	t.Helper()
	c, err := aacparser.NewCodecDataFromMPEG4AudioConfigBytes([]byte{0x12, 0x10})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// mediaSource is a fake relay.Source the test feeds packets into.
type mediaSource struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
}

func newMediaSource(codecs ...av.CodecData) *mediaSource {
	return &mediaSource{codecs: codecs, packets: make(chan *av.Packet, 64), signals: make(chan int)}
}
func (s *mediaSource) Codecs() []av.CodecData     { return s.codecs }
func (s *mediaSource) Packets() <-chan *av.Packet { return s.packets }
func (s *mediaSource) Signals() <-chan int        { return s.signals }
func (s *mediaSource) Close()                     {}

// muxer is a fake Muxer. It is connected at once.
type muxer struct {
	mu      sync.Mutex
	opts    webrtc.Options
	header  error
	write   error
	packets []av.Packet
	updates []av.CodecData
	closed  bool

	once      sync.Once
	connected chan struct{}
	done      chan struct{}
}

func (m *muxer) init() {
	m.once.Do(func() {
		m.connected = make(chan struct{})
		close(m.connected)
		m.done = make(chan struct{})
	})
}

func (m *muxer) Connected() <-chan struct{} { m.init(); return m.connected }
func (m *muxer) Done() <-chan struct{}      { m.init(); return m.done }

func (m *muxer) UpdateCodec(idx int8, c av.CodecData) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.updates = append(m.updates, c)
	return nil
}

func (m *muxer) WriteHeader(codecs []av.CodecData, sdp64 string) (string, error) {
	if m.header != nil {
		return "", m.header
	}
	return "answer:" + sdp64, nil
}

func (m *muxer) WritePacket(p av.Packet) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.packets = append(m.packets, p)
	return m.write
}

func (m *muxer) Close() error {
	m.init()
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.closed = true
		close(m.done)
	}
	return nil
}

func (m *muxer) state() (int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.packets), m.closed
}

type mediaEnv struct {
	reg    *streams.Registry
	srv    *Server
	muxers chan *muxer
}

// newMediaEnv builds a registry over fake sources keyed by URL and a
// server whose muxers are fakes, unless opts sets NewMuxer. URLs without a
// source fail to dial.
func newMediaEnv(t *testing.T, cfgJSON string, sources map[string]*mediaSource, opts ...func(*Options)) *mediaEnv {
	t.Helper()
	cfg, _, err := config.Parse([]byte(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	reg := streams.New(ctx, streams.Options{Defaults: cfg.ChannelDefaults, Relay: relay.Options{
		Dial: func(c relay.Config) (relay.Source, error) {
			if s, ok := sources[c.URL]; ok {
				return s, nil
			}
			return nil, errors.New("dial " + c.URL + ": connection refused")
		},
		RetryDelay:   10 * time.Millisecond,
		CodecTimeout: time.Second,
		Logf:         func(string, ...any) {},
	}})
	t.Cleanup(func() { cancel(); reg.Wait() })
	for id, s := range cfg.Streams {
		if err := reg.AddStream(id, s); err != nil {
			t.Fatal(err)
		}
	}
	e := &mediaEnv{reg: reg, muxers: make(chan *muxer, 8)}
	o := Options{Config: cfg, CodecTimeout: 500 * time.Millisecond}
	o.WebRTC.NewMuxer = func(wo webrtc.Options) Muxer {
		m := &muxer{opts: wo}
		e.muxers <- m
		return m
	}
	for _, f := range opts {
		f(&o)
	}
	e.srv = New(reg, o)
	return e
}

func (e *mediaEnv) post(target string, form url.Values) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", target, strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, r)
	return w
}

func (e *mediaEnv) channel(t *testing.T, s, c string) *streams.Channel {
	t.Helper()
	ch, err := e.reg.Channel(s, c)
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

type fakeViewer struct {
	ch     chan av.Packet
	closed chan struct{}
	once   sync.Once
}

func newViewer() *fakeViewer {
	return &fakeViewer{ch: make(chan av.Packet, 16), closed: make(chan struct{})}
}

func (v *fakeViewer) Packets() <-chan av.Packet { return v.ch }
func (v *fakeViewer) Close()                    { v.once.Do(func() { close(v.closed) }) }

func TestForwardSkipsUnsupportedTracks(t *testing.T) {
	m := &muxer{}
	v := newViewer()
	codecs := []av.CodecData{h264(t), aac(t)}
	v.ch <- av.Packet{Idx: 1, Data: []byte{1}} // AAC
	v.ch <- av.Packet{Idx: 0, Data: []byte{2}} // H.264
	v.ch <- av.Packet{Idx: 7, Data: []byte{3}} // unknown index
	err := Forward(context.Background(), m, v, codecs, 50*time.Millisecond)
	if !errors.Is(err, relay.ErrNoPackets) {
		t.Fatalf("err = %v, want ErrNoPackets", err)
	}
	if len(m.packets) != 1 || m.packets[0].Data[0] != 2 {
		t.Fatalf("muxer got %+v, want only the H.264 packet", m.packets)
	}
	if !m.closed {
		t.Fatal("muxer not closed")
	}
	select {
	case <-v.closed:
	default:
		t.Fatal("viewer not closed")
	}
}

func TestForwardStopsOnMuxerError(t *testing.T) {
	m := &muxer{write: webrtc.ErrClosed}
	v := newViewer()
	v.ch <- av.Packet{Idx: 0, Data: []byte{1}}
	err := Forward(context.Background(), m, v, []av.CodecData{h264(t)}, time.Minute)
	if !errors.Is(err, webrtc.ErrClosed) {
		t.Fatalf("err = %v", err)
	}
	<-v.closed
}

func TestForwardStopsOnShutdown(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m := &muxer{}
	v := newViewer()
	if err := Forward(ctx, m, v, []av.CodecData{h264(t)}, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
	if !m.closed {
		t.Fatal("muxer not closed")
	}
}

func TestForwardStopsWhenPeerLeaves(t *testing.T) {
	m := &muxer{}
	v := newViewer()
	go m.Close() // the browser closed the tab
	if err := Forward(context.Background(), m, v, []av.CodecData{h264(t)}, time.Minute); !errors.Is(err, ErrPeerGone) {
		t.Fatalf("err = %v, want ErrPeerGone", err)
	}
	<-v.closed
}

// codecFakeViewer also reports codec generations, like relay.Viewer.
type codecFakeViewer struct {
	*fakeViewer
	mu     sync.Mutex
	codecs []av.CodecData
	gen    uint64
}

func (v *codecFakeViewer) Codecs() ([]av.CodecData, uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.codecs, v.gen
}

func (v *codecFakeViewer) set(c ...av.CodecData) {
	v.mu.Lock()
	v.codecs, v.gen = c, v.gen+1
	v.mu.Unlock()
}

func TestForwardUpdatesCodecs(t *testing.T) {
	m := &muxer{}
	v := &codecFakeViewer{fakeViewer: newViewer()}
	old := []av.CodecData{h264(t), aac(t)}
	v.set(old...)
	errc := make(chan error, 1)
	go func() { errc <- Forward(context.Background(), m, v, old, 100*time.Millisecond) }()
	v.ch <- av.Packet{Idx: 0, Data: []byte{1}, IsKeyFrame: true}
	eventually(t, "first packet", func() bool { n, _ := m.state(); return n == 1 })
	v.set(h264(t), aac(t)) // new SPS/PPS, same tracks
	v.ch <- av.Packet{Idx: 0, Data: []byte{2}, IsKeyFrame: true}
	if err := <-errc; !errors.Is(err, relay.ErrNoPackets) {
		t.Fatalf("err = %v", err)
	}
	if len(m.updates) != 1 || m.updates[0].Type() != av.H264 {
		t.Fatalf("updates = %v, want one for the H264 track", m.updates)
	}

	// A different track layout ends the viewer: the browser renegotiates.
	m2 := &muxer{}
	v2 := &codecFakeViewer{fakeViewer: newViewer()}
	v2.set(old...)
	go func() { errc <- Forward(context.Background(), m2, v2, old, time.Minute) }()
	v2.ch <- av.Packet{Idx: 0, Data: []byte{1}}
	eventually(t, "first packet", func() bool { n, _ := m2.state(); return n == 1 })
	v2.set(h264(t))
	v2.ch <- av.Packet{Idx: 0, Data: []byte{2}}
	if err := <-errc; !errors.Is(err, ErrCodecsChanged) {
		t.Fatalf("err = %v, want ErrCodecsChanged", err)
	}
}

const camConfig = `{"server": {
	"ice_servers": ["turn:turn.example:3478"], "ice_username": "u", "ice_credential": "p",
	"ice_candidates": ["203.0.113.7"], "webrtc_port_min": 50000, "webrtc_port_max": 50010
}, "streams": {
	"cam": {"name": "cam", "channels": {"0": {"url": "rtsp://cam"}, "1": {"url": "rtsp://aac"}, "2": {"url": "rtsp://down"}}}
}}`

// TestWebRTCRoute: POST .../webrtc with the base64 offer in the form field
// "data" answers the base64 SDP of the muxer as the body, as master did;
// the ICE settings of the config reach the muxer.
func TestWebRTCRoute(t *testing.T) {
	src := newMediaSource(h264(t))
	e := newMediaEnv(t, camConfig, map[string]*mediaSource{"rtsp://cam": src, "rtsp://aac": newMediaSource(aac(t))})
	ch := e.channel(t, "cam", "0")

	w := e.post("/stream/cam/channel/0/webrtc", url.Values{"data": {"b2ZmZXI="}})
	if w.Code != 200 || w.Body.String() != "answer:b2ZmZXI=" {
		t.Fatalf("webrtc: %d %q", w.Code, w.Body)
	}
	m := <-e.muxers
	o := m.opts
	if o.ICEServers[0] != "turn:turn.example:3478" || o.ICEUsername != "u" || o.ICECredential != "p" ||
		o.ICECandidates[0] != "203.0.113.7" || o.PortMin != 50000 || o.PortMax != 50010 || o.Configure == nil {
		t.Fatalf("muxer options not passed: %+v", o)
	}
	eventually(t, "viewer", func() bool { return ch.Status().Viewers == 1 })
	src.packets <- &av.Packet{Idx: 0, Data: []byte{1}, IsKeyFrame: true}
	eventually(t, "packet to reach the muxer", func() bool { n, _ := m.state(); return n >= 1 })
	// The browser goes away: the muxer reports it, the viewer is released.
	m.mu.Lock()
	m.write = webrtc.ErrClosed
	m.mu.Unlock()
	src.packets <- &av.Packet{Idx: 0, Data: []byte{2}}
	eventually(t, "viewer release", func() bool { return ch.Status().Viewers == 0 })

	for _, tc := range []struct {
		path string
		form url.Values
		code int
		text string
	}{
		{"/stream/cam/channel/0/webrtc", url.Values{}, 400, errBadOffer.Error()},
		{"/stream/nope/channel/0/webrtc", url.Values{"data": {"x"}}, 404, errStreamNotFound.Error()},
		{"/stream/cam/channel/9/webrtc", url.Values{"data": {"x"}}, 404, errStreamNotFound.Error()},
		{"/stream/cam/channel/1/webrtc", url.Values{"data": {"x"}}, 415, ErrNoTracks.Error()},
		{"/stream/cam/channel/2/webrtc", url.Values{"data": {"x"}}, 503, errCodecNotReady.Error()},
	} {
		w := e.post(tc.path, tc.form)
		got := response{code: w.Code, header: w.Header(), body: w.Body.String()}
		if got.code != tc.code {
			t.Errorf("%s: %d %s, want %d", tc.path, got.code, got.body, tc.code)
			continue
		}
		if st, p := envelope(t, got); st != 0 || p != tc.text {
			t.Errorf("%s: payload %v, want %q", tc.path, p, tc.text)
		}
	}
}

func TestWebRTCRejectsBadOffer(t *testing.T) {
	e := newMediaEnv(t, camConfig, map[string]*mediaSource{"rtsp://cam": newMediaSource(h264(t))}, func(o *Options) {
		o.WebRTC.NewMuxer = func(webrtc.Options) Muxer {
			return &muxer{header: errors.New("SetRemoteDescription called with no ice-ufrag")}
		}
	})
	w := e.post("/stream/cam/channel/0/webrtc", url.Values{"data": {"bad"}})
	got := response{code: w.Code, header: w.Header(), body: w.Body.String()}
	if st, p := envelope(t, got); got.code != 400 || st != 0 || p != "bad SDP offer" {
		t.Fatalf("bad offer: %d %s", got.code, got.body)
	}
	if strings.Contains(got.body, "ice-ufrag") {
		t.Fatalf("pion error in the answer: %s", got.body)
	}
	if n := e.channel(t, "cam", "0").Status().Viewers; n != 0 {
		t.Fatal("viewer leaked after a failed offer")
	}
	e.srv.viewers.mu.Lock()
	defer e.srv.viewers.mu.Unlock()
	if len(e.srv.viewers.n) != 0 {
		t.Fatalf("viewer count leaked: %v", e.srv.viewers.n)
	}
}

// max_viewers refuses the extra browser with 429 and frees the slot when a
// viewer leaves.
func TestWebRTCMaxViewers(t *testing.T) {
	src := newMediaSource(h264(t))
	e := newMediaEnv(t, `{"server": {}, "streams": {"cam": {"channels": {
		"0": {"url": "rtsp://cam", "max_viewers": 2}, "1": {"url": "rtsp://cam"}}}}}`,
		map[string]*mediaSource{"rtsp://cam": src})
	offer := url.Values{"data": {"b2ZmZXI="}}
	var ms []*muxer
	for i := 0; i < 2; i++ {
		if w := e.post("/stream/cam/channel/0/webrtc", offer); w.Code != 200 {
			t.Fatalf("viewer %d: %d %s", i, w.Code, w.Body)
		}
		ms = append(ms, <-e.muxers)
	}
	w := e.post("/stream/cam/channel/0/webrtc", offer)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "maximum number of viewers") {
		t.Fatalf("third viewer: %d %s", w.Code, w.Body)
	}
	// Other channels are not limited.
	for i := 0; i < 3; i++ {
		if w := e.post("/stream/cam/channel/1/webrtc", offer); w.Code != 200 {
			t.Fatalf("unlimited channel: %d", w.Code)
		}
		<-e.muxers
	}
	ms[0].Close() // a viewer that leaves gives its slot back
	eventually(t, "slot to be freed", func() bool {
		w := e.post("/stream/cam/channel/0/webrtc", offer)
		if w.Code == 200 {
			<-e.muxers
		}
		return w.Code == 200
	})
}

// TestWebRTCChannelStops: deleting the channel closes its WebRTC viewers
// (Viewer.Packets is never closed, the channel's Done is).
func TestWebRTCChannelStops(t *testing.T) {
	src := newMediaSource(h264(t))
	e := newMediaEnv(t, camConfig, map[string]*mediaSource{"rtsp://cam": src})
	ch := e.channel(t, "cam", "0")
	if w := e.post("/stream/cam/channel/0/webrtc", url.Values{"data": {"b2ZmZXI="}}); w.Code != 200 {
		t.Fatalf("webrtc: %d %s", w.Code, w.Body)
	}
	m := <-e.muxers
	eventually(t, "viewer", func() bool { return ch.Status().Viewers == 1 })
	if err := e.reg.DeleteChannel("cam", "0"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "muxer close", func() bool { _, closed := m.state(); return closed })
	eventually(t, "viewer release", func() bool { return ch.Status().Viewers == 0 })
}

// TestWebRTCToken: the route asks the token backend with proto "WebRTC",
// as master did, and is refused without access.
func TestWebRTCToken(t *testing.T) {
	b := newTokenBackend(t)
	b.set(`{"status":"0"}`, 0)
	e := newMediaEnv(t, `{"server": {"token": {"enable": true, "backend": "`+b.URL+`"}}, "streams": {
		"cam": {"channels": {"0": {"url": "rtsp://cam"}}}}}`,
		map[string]*mediaSource{"rtsp://cam": newMediaSource(h264(t))})
	w := e.post("/stream/cam/channel/0/webrtc?token=abc", url.Values{"data": {"b2ZmZXI="}})
	if w.Code != http.StatusForbidden {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	if req, _, _ := b.last(); req.Proto != ProtoWebRTC || req.Stream != "cam" || req.Channel != "0" || req.Token != "abc" {
		t.Fatalf("backend got %+v", req)
	}
	b.set(`{"status":"1"}`, 0)
	w = e.post("/stream/cam/channel/0/webrtc?token=abc", url.Values{"data": {"b2ZmZXI="}})
	if body, _ := io.ReadAll(w.Body); w.Code != 200 || string(body) != "answer:b2ZmZXI=" {
		t.Fatalf("allowed: %d %s", w.Code, body)
	}
}

// TestWebRTCBodyLimit: the offer is read from an urlencoded or a multipart
// form (FormData); a body over 64 KB is refused before it fills memory, and
// a multipart upload leaves no temporary files.
func TestWebRTCBodyLimit(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	e := newMediaEnv(t, camConfig, map[string]*mediaSource{"rtsp://cam": newMediaSource(h264(t))})
	const target = "/stream/cam/channel/0/webrtc"

	multipartBody := func(fields map[string]string, file []byte) (*bytes.Buffer, string) {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			mw.WriteField(k, v)
		}
		if file != nil {
			fw, _ := mw.CreateFormFile("upload", "big.bin")
			fw.Write(file)
		}
		mw.Close()
		return &buf, mw.FormDataContentType()
	}
	send := func(body io.Reader, ctype string) response {
		r := httptest.NewRequest("POST", target, body)
		r.Header.Set("Content-Type", ctype)
		w := httptest.NewRecorder()
		e.srv.ServeHTTP(w, r)
		return response{code: w.Code, header: w.Header(), body: w.Body.String()}
	}

	// FormData of the master UI is accepted.
	body, ctype := multipartBody(map[string]string{"data": "b2ZmZXI="}, nil)
	if got := send(body, ctype); got.code != 200 || got.body != "answer:b2ZmZXI=" {
		t.Fatalf("multipart offer: %d %s", got.code, got.body)
	}
	<-e.muxers

	big := bytes.Repeat([]byte("x"), 1<<20)
	body, ctype = multipartBody(map[string]string{"data": "b2ZmZXI="}, big)
	if got := send(body, ctype); got.code != http.StatusRequestEntityTooLarge && got.code != http.StatusBadRequest {
		t.Fatalf("large multipart: %d %s", got.code, got.body)
	}
	form := url.Values{"data": {"b2ZmZXI="}, "pad": {string(big)}}.Encode()
	if got := send(strings.NewReader(form), "application/x-www-form-urlencoded"); got.code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large urlencoded: %d %s", got.code, got.body)
	}
	if files, _ := os.ReadDir(tmp); len(files) != 0 {
		t.Fatalf("temporary files left: %v", files)
	}
	select {
	case <-e.muxers:
		t.Fatal("a muxer was created for a refused body")
	default:
	}
}

func TestForwardVideoTimeout(t *testing.T) {
	for _, tc := range []struct {
		name        string
		keyTimeout  time.Duration
		packets     []av.Packet
		wantTimeout bool
	}{
		{"audio alone cannot mask missing video", 0, []av.Packet{{Idx: 1}}, true},
		{"ignored tracks cannot mask missing video", 0, []av.Packet{{Idx: 2}}, true},
		{"ordinary video counts by default", 0, []av.Packet{{Idx: 0}}, false},
		{"delta packets cannot mask missing IDR", time.Second, []av.Packet{{Idx: 0}, {Idx: 1}}, true},
		{"IDR refreshes deadline", time.Second, []av.Packet{{Idx: 0, IsKeyFrame: true}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, v := &muxer{}, newViewer()
				ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
				defer cancel()
				go func() {
					for {
						for _, p := range tc.packets {
							select {
							case <-v.closed:
								return
							case v.ch <- p:
							}
							select {
							case <-v.closed:
								return
							case <-time.After(100 * time.Millisecond):
							}
						}
					}
				}()
				err := forward(ctx, m, v, []av.CodecData{h264(t), codec.NewPCMMulawCodecData(), aac(t)}, time.Second, tc.keyTimeout)
				want := context.DeadlineExceeded
				if tc.wantTimeout {
					want = relay.ErrNoPackets
				}
				if !errors.Is(err, want) || !m.closed {
					t.Fatalf("err=%v, want %v, closed=%v", err, want, m.closed)
				}
			})
		})
	}
}

func TestForwardAudioOnlyDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, v := &muxer{}, newViewer()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		go func() {
			for {
				select {
				case <-v.closed:
					return
				case <-time.After(100 * time.Millisecond):
					v.ch <- av.Packet{Idx: 0}
				}
			}
		}()
		err := forward(ctx, m, v, []av.CodecData{codec.NewPCMMulawCodecData()}, time.Second, time.Second)
		if !errors.Is(err, context.DeadlineExceeded) || !m.closed {
			t.Fatalf("audio-only viewer stopped: %v", err)
		}
	})
}
