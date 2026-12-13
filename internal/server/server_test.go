package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/h264parser"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// Real SPS/PPS of a 640x480 baseline stream (vdk av/relay relay_test.go).
var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

// fakeSource is a connected camera that stays open until closed.
type fakeSource struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	signals chan int
}

func (f *fakeSource) Codecs() []av.CodecData     { return f.codecs }
func (f *fakeSource) Packets() <-chan *av.Packet { return f.packets }
func (f *fakeSource) Signals() <-chan int        { return f.signals }
func (f *fakeSource) Close()                     {}
func (f *fakeSource) Bitrate() int64             { return 4000 }

var errRefused = errors.New("connection refused")

// fakeDial connects URLs that start with "fake://"; every other camera is
// refused, like the unreachable cameras of the master recordings.
func fakeDial(t *testing.T) func(relay.Config) (relay.Source, error) {
	return func(cfg relay.Config) (relay.Source, error) {
		if !strings.HasPrefix(cfg.URL, "fake://") {
			return nil, errRefused
		}
		c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
		if err != nil {
			t.Error(err)
		}
		return &fakeSource{codecs: []av.CodecData{c}, packets: make(chan *av.Packet), signals: make(chan int)}, nil
	}
}

type testEnv struct {
	t    *testing.T
	reg  *streams.Registry
	srv  *Server
	path string // config.json the server saves to
}

// newEnv starts a registry with the streams of cfgJSON and a server over
// it. The config is saved to a file in a temporary directory.
func newEnv(t *testing.T, cfgJSON string, opts ...func(*Options)) *testEnv {
	t.Helper()
	cfg, _, err := config.Parse([]byte(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	reg := streams.New(ctx, streams.Options{Defaults: cfg.ChannelDefaults, Relay: relay.Options{
		Dial:          fakeDial(t),
		RetryDelay:    10 * time.Millisecond,
		IdleTimeout:   time.Second,
		PacketTimeout: time.Second,
		CodecTimeout:  time.Second,
		Logf:          func(string, ...any) {},
	}})
	t.Cleanup(func() { cancel(); reg.Wait() })
	for id, s := range cfg.Streams {
		if err := reg.AddStream(id, s); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	o := Options{Config: cfg, ConfigPath: path, CodecTimeout: 200 * time.Millisecond}
	for _, f := range opts {
		f(&o)
	}
	return &testEnv{t: t, reg: reg, srv: New(reg, o), path: path}
}

type response struct {
	code   int
	header http.Header
	body   string
}

// do sends one request to the server.
func (e *testEnv) do(method, path, body string, hdr ...string) response {
	e.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" || method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, req)
	return response{code: w.Code, header: w.Header(), body: w.Body.String()}
}

// envelope decodes {status, payload}.
func envelope(t *testing.T, r response) (int, any) {
	t.Helper()
	if ct := r.header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want application/json; charset=utf-8 (body %s)", ct, r.body)
	}
	var m struct {
		Status  *int `json:"status"`
		Payload any  `json:"payload"`
	}
	if err := json.Unmarshal([]byte(r.body), &m); err != nil || m.Status == nil {
		t.Fatalf("body is not the envelope: %v: %s", err, r.body)
	}
	return *m.Status, m.Payload
}

// savedStreams reads config.json as the server saved it.
func (e *testEnv) savedStreams() map[string]config.Stream {
	e.t.Helper()
	cfg, _, err := config.Load(e.path)
	if err != nil {
		e.t.Fatal(err)
	}
	return cfg.Streams
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// fakeHandler stands for a route of a later stage.
func fakeHandler(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "reached") }
