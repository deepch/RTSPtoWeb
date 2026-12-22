package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

const basicUP = "Basic dTpw" // u:p

// TestBasicAuth: with http_login and http_password the management API is
// closed; http_auth closes the UI pages as well; /static and the video
// routes stay open (master apiHTTPRouter.go).
func TestBasicAuth(t *testing.T) {
	for _, httpAuth := range []bool{false, true} {
		cfg := `{"server": {"http_login": "u", "http_password": "p", "http_auth": ` + map[bool]string{false: "false", true: "true"}[httpAuth] + `}, "streams": {}}`
		e := newEnv(t, cfg)
		e.srv.page("GET /pages/stream/list", fakeHandler)
		e.srv.static("GET /static/", http.HandlerFunc(fakeHandler))
		e.srv.video("GET /stream/{uuid}/channel/{channel}/hls/live/index.m3u8", ProtoHLS, fakeHandler)

		for _, tc := range []struct {
			method, path string
			closed       bool
		}{
			{"GET", "/streams", true},
			{"POST", "/stream/a/add", true},
			{"GET", "/stream/a/channel/0/codec", true},
			{"GET", "/stream/a/delete", true},
			{"GET", "/pages/stream/list", httpAuth},
			{"GET", "/static/app.js", false},
			{"GET", "/stream/a/channel/0/hls/live/index.m3u8", false},
			{"OPTIONS", "/streams", false},
		} {
			got := e.do(tc.method, tc.path, "")
			if closed := got.code == http.StatusUnauthorized; closed != tc.closed {
				t.Errorf("http_auth=%v %s %s without credentials: %d, closed want %v", httpAuth, tc.method, tc.path, got.code, tc.closed)
			}
			if tc.closed {
				envelope(t, got)
				if got := e.do(tc.method, tc.path, "", "Authorization", "Basic dTp4"); got.code != http.StatusUnauthorized {
					t.Errorf("%s with a wrong password: %d", tc.path, got.code)
				}
				if got := e.do(tc.method, tc.path, "", "Authorization", basicUP); got.code == http.StatusUnauthorized {
					t.Errorf("%s with credentials: %d", tc.path, got.code)
				}
			}
		}
	}
}

// TestBasicAuthNeedsBoth: a login without a password leaves the API open,
// as in master.
func TestBasicAuthNeedsBoth(t *testing.T) {
	e := newEnv(t, `{"server": {"http_login": "u"}, "streams": {}}`)
	if got := e.do("GET", "/streams", ""); got.code != http.StatusOK {
		t.Errorf("got %d", got.code)
	}
}

// tokenBackend is a fake token backend.
type tokenBackend struct {
	*httptest.Server
	mu     sync.Mutex
	reqs   []tokenRequest
	ctypes []string
	answer string
	delay  time.Duration
}

func newTokenBackend(t *testing.T) *tokenBackend {
	b := &tokenBackend{answer: `{"status":"1"}`}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req tokenRequest
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &req); err != nil {
			t.Errorf("backend got %q: %v", data, err)
		}
		b.mu.Lock()
		b.reqs = append(b.reqs, req)
		b.ctypes = append(b.ctypes, r.Header.Get("Content-Type"))
		answer, delay := b.answer, b.delay
		b.mu.Unlock()
		if r.Method != http.MethodPost {
			t.Errorf("backend method %s", r.Method)
		}
		time.Sleep(delay)
		io.WriteString(w, answer)
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *tokenBackend) set(answer string, delay time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answer, b.delay = answer, delay
}

func (b *tokenBackend) last() (tokenRequest, string, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.reqs) == 0 {
		return tokenRequest{}, "", 0
	}
	return b.reqs[len(b.reqs)-1], b.ctypes[len(b.ctypes)-1], len(b.reqs)
}

// TestToken: the request format of master, access only with
// {"status":"1"}, refusal 401 without a token and 403 with one, every
// proto, and the management API is not asked.
func TestToken(t *testing.T) {
	b := newTokenBackend(t)
	// The httptest peer 192.0.2.1 is the trusted proxy that adds
	// X-Forwarded-For; the cache is off so every request asks.
	e := newEnv(t, `{"server": {"trusted_proxies": ["192.0.2.1", "10.0.0.0/8"], "token": {"enable": true, "cache_ttl": "0", "backend": "`+b.URL+`"}}, "streams": {}}`,
		func(o *Options) { o.TokenTimeout = 200 * time.Millisecond })
	routes := map[string]string{
		ProtoHLS:    "GET /stream/{uuid}/channel/{channel}/hls/live/index.m3u8",
		ProtoMSE:    "GET /stream/{uuid}/channel/{channel}/mse",
		ProtoWebRTC: "POST /stream/{uuid}/channel/{channel}/webrtc",
		ProtoSave:   "GET /test/stream/{uuid}/channel/{channel}/save", // the real route is in TestSaveMP4Token
	}
	paths := map[string]string{
		ProtoHLS:    "/stream/cam/channel/1/hls/live/index.m3u8",
		ProtoMSE:    "/stream/cam/channel/1/mse",
		ProtoWebRTC: "/stream/cam/channel/1/webrtc",
		ProtoSave:   "/test/stream/cam/channel/1/save",
	}
	method := func(proto string) string {
		if proto == ProtoWebRTC {
			return "POST"
		}
		return "GET"
	}
	// A route the server already has (a player of stage 4) is tested as
	// it is: past the token it answers for the missing stream itself.
	real := map[string]bool{}
	for proto, pattern := range routes {
		if _, p := e.srv.mux.Handler(httptest.NewRequest(method(proto), paths[proto], nil)); p == pattern {
			real[proto] = true
			continue
		}
		e.srv.video(pattern, proto, fakeHandler)
	}

	for proto, path := range paths {
		got := e.do(method(proto), path+"?token=abc", "", "X-Forwarded-For", "203.0.113.7, 10.0.0.1")
		switch {
		case real[proto]:
			if got.code == http.StatusUnauthorized || got.code == http.StatusForbidden {
				t.Errorf("%s allowed: %d %s", proto, got.code, got.body)
			}
		case got.code != http.StatusOK || got.body != "reached":
			t.Errorf("%s allowed: %d %s", proto, got.code, got.body)
		}
		req, ctype, _ := b.last()
		want := tokenRequest{Proto: proto, Stream: "cam", Channel: "1", Token: "abc", IP: "203.0.113.7"}
		if req != want || ctype != "application/json; charset=UTF-8" {
			t.Errorf("%s: backend got %+v %q, want %+v", proto, req, ctype, want)
		}
	}

	path := paths[ProtoHLS]
	for _, tc := range []struct {
		answer string
		delay  time.Duration
		query  string
		code   int
	}{
		{`{"status":"0"}`, 0, "?token=abc", http.StatusForbidden},
		{`{"status":"0"}`, 0, "", http.StatusUnauthorized},
		{`{"status":1}`, 0, "?token=abc", http.StatusForbidden}, // a number is not "1", as in master
		{`not json`, 0, "?token=abc", http.StatusForbidden},
		{`{"status":"1"}`, time.Second, "?token=abc", http.StatusForbidden}, // timeout
		{`{"status":"1"}`, 0, "", http.StatusOK},                            // the backend may allow without a token
	} {
		b.set(tc.answer, tc.delay)
		got := e.do("GET", path+tc.query, "")
		if got.code != tc.code {
			t.Errorf("backend %s (delay %v) query %q: %d, want %d", tc.answer, tc.delay, tc.query, got.code, tc.code)
		}
		if tc.code != http.StatusOK {
			if st, p := envelope(t, got); st != 0 || p != errUnauthorized.Error() {
				t.Errorf("refusal body %s", got.body)
			}
		}
	}
	b.set(`{"status":"1"}`, 0)

	// the IP falls back to X-Real-IP, then to the peer
	e.do("GET", path, "", "X-Real-IP", "198.51.100.2")
	if req, _, _ := b.last(); req.IP != "198.51.100.2" {
		t.Errorf("X-Real-IP: %q", req.IP)
	}
	e.do("GET", path, "")
	if req, _, _ := b.last(); req.IP != "192.0.2.1" { // httptest peer
		t.Errorf("peer: %q", req.IP)
	}

	// the management API does not ask the backend
	_, _, n := b.last()
	e.do("GET", "/streams", "")
	if _, _, n2 := b.last(); n2 != n {
		t.Error("token backend asked for /streams")
	}
}

// TestTokenBackendDown: an unreachable backend refuses.
func TestTokenBackendDown(t *testing.T) {
	b := newTokenBackend(t)
	url := b.URL
	b.Close()
	e := newEnv(t, `{"server": {"token": {"enable": true, "backend": "`+url+`"}}, "streams": {}}`)
	e.srv.video("GET /test/stream/{uuid}/channel/{channel}/mse", ProtoMSE, fakeHandler)
	if got := e.do("GET", "/test/stream/a/channel/0/mse?token=x", ""); got.code != http.StatusForbidden {
		t.Errorf("got %d %s", got.code, got.body)
	}
}

// TestTokenDisabled: without token.enable the backend is not asked.
func TestTokenDisabled(t *testing.T) {
	b := newTokenBackend(t)
	e := newEnv(t, `{"server": {"token": {"enable": false, "backend": "`+b.URL+`"}}, "streams": {}}`)
	e.srv.video("GET /test/stream/{uuid}/channel/{channel}/mse", ProtoMSE, fakeHandler)
	if got := e.do("GET", "/test/stream/a/channel/0/mse", ""); got.code != http.StatusOK {
		t.Errorf("got %d", got.code)
	}
	if _, _, n := b.last(); n != 0 {
		t.Error("backend asked")
	}
}

// TestCORS: any origin without credentials by default; with
// cross_origin_domains only those, with credentials (RTSPtoWebRTC).
// OPTIONS is 204 everywhere, before Basic Auth.
func TestCORS(t *testing.T) {
	e := newEnv(t, emptyConfig)
	got := e.do("GET", "/streams", "", "Origin", "https://a.example")
	if h := got.header; h.Get("Access-Control-Allow-Origin") != "*" || h.Get("Access-Control-Allow-Credentials") != "" {
		t.Errorf("default: %v", h)
	}
	if m := got.header.Get("Access-Control-Allow-Methods"); m != "POST, OPTIONS, GET, PUT, DELETE" {
		t.Errorf("methods %q", m)
	}

	e = newEnv(t, `{"server": {"http_login": "u", "http_password": "p", "cross_origin_domains": ["https://a.example"]}, "streams": {}}`)
	got = e.do("GET", "/streams", "", "Origin", "https://a.example", "Authorization", basicUP)
	if h := got.header; h.Get("Access-Control-Allow-Origin") != "https://a.example" || h.Get("Access-Control-Allow-Credentials") != "true" || h.Get("Vary") != "Origin" {
		t.Errorf("listed origin: %v", h)
	}
	got = e.do("GET", "/streams", "", "Origin", "https://evil.example", "Authorization", basicUP)
	if h := got.header.Get("Access-Control-Allow-Origin"); h != "" {
		t.Errorf("other origin allowed: %q", h)
	}

	// "*" in the list is any origin, never with credentials
	for _, list := range []string{`["*"]`, `["https://a.example", "*"]`} {
		e := newEnv(t, `{"server": {"cross_origin_domains": `+list+`}, "streams": {}}`)
		for _, origin := range []string{"https://a.example", "https://evil.example"} {
			h := e.do("GET", "/streams", "", "Origin", origin).header
			if h.Get("Access-Control-Allow-Origin") != "*" || h.Get("Access-Control-Allow-Credentials") != "" {
				t.Errorf("%s, origin %s: %v", list, origin, h)
			}
		}
	}
	for _, p := range []string{"/streams", "/stream/a/add", "/stream/a/channel/0/webrtc", "/anything"} {
		got := e.do("OPTIONS", p, "", "Origin", "https://a.example")
		if got.code != http.StatusNoContent || got.body != "" {
			t.Errorf("OPTIONS %s: %d %q", p, got.code, got.body)
		}
		if got.header.Get("Access-Control-Allow-Origin") != "https://a.example" {
			t.Errorf("OPTIONS %s: no CORS headers", p)
		}
	}
}
