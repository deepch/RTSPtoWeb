package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/deepch/RTSPtoWeb/internal/catalog"
	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av/relay"
)

func TestRoutesAndCatalogJSON(t *testing.T) {
	_, hs := newHTTP(t, demoBody("", "", false, true, false, ""))

	code, msg := call(t, http.MethodGet, hs.URL+"/streams", "", "", "")
	if code != http.StatusOK || msg.Status != 1 {
		t.Fatalf("streams %d %+v", code, msg)
	}
	var streams map[string]streamJSON
	if err := json.Unmarshal(msg.Payload, &streams); err != nil {
		t.Fatal(err)
	}
	demo := streams["demo"]
	if demo.Name != "Demo" || !demo.Channels["0"].Audio || !demo.Channels["0"].OnDemand || demo.Channels["0"].URL != "rtsp://127.0.0.1/cam" {
		t.Fatalf("demo %+v", demo)
	}

	code, msg = call(t, http.MethodPost, hs.URL+"/stream/extra/add", "", "", `{"name":"Extra","channels":{"0":{"url":"rtsp://127.0.0.1/extra","debug":true}}}`)
	if code != http.StatusOK || msg.Status != 1 || payloadString(t, msg) != success {
		t.Fatalf("add %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodGet, hs.URL+"/stream/extra/channel/0/info", "", "", "")
	if code != http.StatusOK || msg.Status != 1 {
		t.Fatalf("info %d %+v", code, msg)
	}
	var ch channelJSON
	if err := json.Unmarshal(msg.Payload, &ch); err != nil {
		t.Fatal(err)
	}
	if !ch.Audio || !ch.OnDemand || !ch.Debug || ch.URL != "rtsp://127.0.0.1/extra" {
		t.Fatalf("omitted audio overrode the default: %+v", ch)
	}

	code, msg = call(t, http.MethodPost, hs.URL+"/stream/extra/add", "", "", `{"name":"Extra"}`)
	if code != http.StatusInternalServerError || msg.Status != 0 || payloadString(t, msg) != "stream already exists" {
		t.Fatalf("exists %d %+v", code, msg)
	}

	code, msg = call(t, http.MethodPost, hs.URL+"/stream/extra/edit", "", "", `{"name":"Renamed","channels":{"1":{"url":"rtsp://127.0.0.1/b"}}}`)
	if code != http.StatusOK || payloadString(t, msg) != success {
		t.Fatalf("edit %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodGet, hs.URL+"/stream/extra/info", "", "", "")
	if err := json.Unmarshal(msg.Payload, &struct{ Name string }{}); err != nil {
		t.Fatal(err)
	}
	var edited streamJSON
	if err := json.Unmarshal(msg.Payload, &edited); err != nil {
		t.Fatal(err)
	}
	if edited.Name != "Renamed" || len(edited.Channels) != 1 || edited.Channels["1"].URL != "rtsp://127.0.0.1/b" {
		t.Fatalf("edit replaced channels: %+v", edited)
	}

	code, msg = call(t, http.MethodPost, hs.URL+"/stream/extra/channel/1/add", "", "", `{"url":"rtsp://127.0.0.1/c"}`)
	if payloadString(t, msg) != "stream channel already exists" {
		t.Fatalf("channel add %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodPost, hs.URL+"/stream/extra/channel/2/add", "", "", `{"url":"rtsp://127.0.0.1/c"}`)
	if code != http.StatusOK || payloadString(t, msg) != success {
		t.Fatalf("channel add new %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodGet, hs.URL+"/stream/extra/channel/2/reload", "", "", "")
	if code != http.StatusOK || payloadString(t, msg) != success {
		t.Fatalf("channel reload %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodGet, hs.URL+"/stream/extra/reload", "", "", "")
	if code != http.StatusOK || payloadString(t, msg) != success {
		t.Fatalf("stream reload %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodGet, hs.URL+"/stream/extra/channel/2/delete", "", "", "")
	if code != http.StatusOK || payloadString(t, msg) != success {
		t.Fatalf("channel delete %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodGet, hs.URL+"/stream/missing/info", "", "", "")
	if code != http.StatusInternalServerError || payloadString(t, msg) != "stream not found" {
		t.Fatalf("missing %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodGet, hs.URL+"/stream/extra/delete", "", "", "")
	if code != http.StatusOK || payloadString(t, msg) != success {
		t.Fatalf("delete %d %+v", code, msg)
	}

	code, msg = call(t, http.MethodPost, hs.URL+"/streams/multi/control/add", "", "", `{"streams":{"a":{"name":"A","channels":{"0":{"url":"rtsp://127.0.0.1/a"}}},"b":{"name":"B","channels":{"0":{"url":"rtsp://127.0.0.1/b"}}}}}`)
	if code != http.StatusOK || msg.Status != 1 {
		t.Fatalf("multi add %d %s", code, msg.Payload)
	}
	code, msg = call(t, http.MethodPost, hs.URL+"/streams/multi/control/add", "", "", `{"streams":{}}`)
	if code != http.StatusBadRequest || payloadString(t, msg) != "streams len zero" {
		t.Fatalf("multi empty %d %+v", code, msg)
	}
	code, msg = call(t, http.MethodPost, hs.URL+"/streams/multi/control/delete", "", "", `["a","missing"]`)
	if code != http.StatusOK || msg.Status != 0 {
		t.Fatalf("multi delete %d %s", code, msg.Payload)
	}
	code, msg = call(t, http.MethodPost, hs.URL+"/stream/demo/edit", "", "", `{`)
	if code != http.StatusBadRequest || msg.Status != 0 {
		t.Fatalf("bad json %d %+v", code, msg)
	}

	req, err := http.NewRequest(http.MethodOptions, hs.URL+"/streams", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("options %d origin %q", resp.StatusCode, resp.Header.Get("Access-Control-Allow-Origin"))
	}

	pages := []string{
		"/",
		"/pages/stream/list",
		"/pages/stream/add",
		"/pages/stream/edit/demo",
		"/pages/player/hls/demo/0",
		"/pages/player/mse/demo/0",
		"/pages/player/webrtc/demo/0",
		"/pages/player/all/demo/0",
		"/pages/multiview",
		"/pages/multiview/full?controls",
		"/pages/documentation",
		"/static/js/app.js",
	}
	for _, path := range pages {
		resp, err := http.Get(hs.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %d %s", path, resp.StatusCode, body)
		}
		if path == "/pages/player/hls/demo/0" && !bytesContains(body, `data-page="play_hls"`) {
			t.Fatalf("hls page: %s", body)
		}
		if path == "/pages/multiview/full?controls" && !bytesContains(body, "Close") {
			t.Fatalf("fullscreen controls: %s", body)
		}
	}

	resp, err = http.Post(hs.URL+"/pages/multiview/full", "application/json", strings.NewReader(`{"grid":6,"player":{"1":{"uuid":"demo","channel":0,"playerType":"hls"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !bytesContains(body, `data-grid="6"`) || !bytesContains(body, `data-uuid="demo"`) || !bytesContains(body, `data-type="hls"`) {
		t.Fatalf("fullscreen post %d %s", resp.StatusCode, body)
	}

	off, offSrv := newHTTP(t, demoBody("", "", false, false, false, ""))
	_ = off
	for _, path := range []string{"/", "/pages/player/hls/demo/0", "/static/js/app.js"} {
		resp, err := http.Get(offSrv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("demo off %s %d", path, resp.StatusCode)
		}
	}
	if code, _ := call(t, http.MethodGet, offSrv.URL+"/streams", "", "", ""); code != http.StatusOK {
		t.Fatalf("api with demo off %d", code)
	}
}

func TestBasicAuthBoundary(t *testing.T) {
	players := []string{
		"/pages/player/hls/demo/0",
		"/pages/player/mse/demo/0",
		"/pages/player/webrtc/demo/0",
		"/pages/player/all/demo/0",
	}
	cases := []struct {
		name      string
		login     string
		password  string
		httpAuth  bool
		apiOpen   bool
		pagesOpen bool
	}{
		{name: "neither", apiOpen: true, pagesOpen: true},
		{name: "login only", login: "demo", apiOpen: true, pagesOpen: true},
		{name: "password only", password: "demo", apiOpen: true, pagesOpen: true},
		{name: "both, pages public", login: "demo", password: "demo", apiOpen: false, pagesOpen: true},
		{name: "both, pages locked", login: "demo", password: "demo", httpAuth: true, apiOpen: false, pagesOpen: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, hs := newHTTP(t, demoBody(tc.login, tc.password, tc.httpAuth, true, false, ""))
			s.openFn = func(context.Context, string, string) (server.Source, func(), error) {
				return nil, nil, errors.New("no camera")
			}
			code, _ := call(t, http.MethodGet, hs.URL+"/streams", "", "", "")
			if tc.apiOpen && code == http.StatusUnauthorized {
				t.Fatal("api required basic auth")
			}
			if !tc.apiOpen && code != http.StatusUnauthorized {
				t.Fatalf("api %d, want 401", code)
			}
			if !tc.apiOpen {
				code, msg := call(t, http.MethodGet, hs.URL+"/streams", tc.login, tc.password, "")
				if code != http.StatusOK || msg.Status != 1 {
					t.Fatalf("good basic %d %+v", code, msg)
				}
				code, _ = call(t, http.MethodGet, hs.URL+"/streams", tc.login, "nope", "")
				if code != http.StatusUnauthorized {
					t.Fatalf("bad password %d", code)
				}
			}
			for _, path := range append([]string{"/"}, players...) {
				resp, err := http.Get(hs.URL + path)
				if err != nil {
					t.Fatal(err)
				}
				resp.Body.Close()
				if tc.pagesOpen && resp.StatusCode == http.StatusUnauthorized {
					t.Fatalf("%s required basic auth", path)
				}
				if !tc.pagesOpen && resp.StatusCode != http.StatusUnauthorized {
					t.Fatalf("%s %d, want 401", path, resp.StatusCode)
				}
			}
			resp, err := http.Get(hs.URL + "/static/js/app.js")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("static %d", resp.StatusCode)
			}
			resp, err = http.Get(hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8")
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode == http.StatusUnauthorized {
				t.Fatal("hls required basic auth")
			}
		})
	}
}

func TestTokenEnableOffDoesNotAsk(t *testing.T) {
	var calls int
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "no", http.StatusForbidden)
	}))
	t.Cleanup(backend.Close)

	s, hs := newHTTP(t, demoBody("", "", false, true, false, backend.URL))
	s.openFn = func(context.Context, string, string) (server.Source, func(), error) {
		return nil, nil, errors.New("no camera")
	}
	code, _ := call(t, http.MethodGet, hs.URL+"/stream/demo/channel/0/hls/live/index.m3u8?token=abc", "", "", "")
	if code == http.StatusUnauthorized {
		t.Fatal("token.enable false refused the stream")
	}
	if calls != 0 {
		t.Fatal("backend was called while token.enable is false")
	}
}

func TestTokenEnableAsk(t *testing.T) {
	var mu sync.Mutex
	var calls int
	var last authReq
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var got authReq
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		mu.Lock()
		calls++
		last = got
		allow := got.Token == "yes"
		mu.Unlock()
		status := "0"
		if allow {
			status = "1"
		}
		_ = json.NewEncoder(w).Encode(authRes{Status: status})
	}))
	t.Cleanup(backend.Close)

	s, hs := newHTTP(t, demoBody("", "", false, true, true, backend.URL))
	s.openFn = func(context.Context, string, string) (server.Source, func(), error) {
		return nil, nil, errors.New("no camera")
	}

	code, msg := call(t, http.MethodGet, hs.URL+"/streams?token=yes", "", "", "")
	if code != http.StatusOK {
		t.Fatalf("management %d", code)
	}
	if calls != 0 {
		t.Fatal("token.enable covered the API")
	}

	code, msg = call(t, http.MethodGet, hs.URL+"/stream/demo/channel/0/hls/live/index.m3u8?token=no", "", "", "")
	if code != http.StatusUnauthorized || msg.Status != 0 || payloadString(t, msg) != "stream request unauthorized" {
		t.Fatalf("deny %d %+v", code, msg)
	}
	mu.Lock()
	got := last
	mu.Unlock()
	if got.Proto != "HLS" || got.Stream != "demo" || got.Channel != "0" || got.Token != "no" || got.IP == "" {
		t.Fatalf("auth request %+v", got)
	}

	before := calls
	code, _ = call(t, http.MethodGet, hs.URL+"/stream/missing/channel/0/hls/live/index.m3u8?token=yes", "", "", "")
	if code != http.StatusInternalServerError {
		t.Fatalf("missing %d", code)
	}
	if calls != before {
		t.Fatal("unknown stream asked the token backend")
	}

	paths := []struct {
		path  string
		proto string
	}{
		{"/stream/demo/channel/0/hls/live/segment/0/file.ts?token=yes", "HLS"},
		{"/stream/demo/channel/0/hls/live/master.m3u8?token=yes", "HLS"},
		{"/stream/demo/channel/0/hls/live/init.mp4?token=yes", "HLS"},
		{"/stream/demo/channel/0/hls/live/segment/0/file.m4s?token=yes", "HLS"},
		{"/stream/demo/channel/0/hlsll/live/init.mp4?token=yes", "HLS"},
		{"/stream/demo/channel/0/mse?token=yes", "WS"},
		{"/stream/demo/channel/0/save/mp4/fragment/1s?token=yes", "save"},
	}
	for _, path := range paths {
		before = calls
		resp, err := http.Get(hs.URL + path.path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			t.Fatalf("%s unauthorized", path.path)
		}
		mu.Lock()
		got = last
		n := calls
		mu.Unlock()
		if n == before || got.Proto != path.proto {
			t.Fatalf("%s calls %d proto %q", path.path, n-before, got.Proto)
		}
	}

	form := strings.NewReader("data=YQ==")
	req, err := http.NewRequest(http.MethodPost, hs.URL+"/stream/demo/channel/0/webrtc?token=yes", form)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		t.Fatal("webrtc unauthorized")
	}
	mu.Lock()
	got = last
	mu.Unlock()
	if got.Proto != "WebRTC" {
		t.Fatalf("webrtc proto %q", got.Proto)
	}
}

func TestTokenRedirectDoesNotFollow(t *testing.T) {
	var sinkCalls atomic.Int32
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sinkCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"1"}`))
	}))
	t.Cleanup(sink.Close)

	var backendCalls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Location", sink.URL)
		w.WriteHeader(http.StatusTemporaryRedirect)
		_, _ = w.Write([]byte(`{"status":"1"}`))
	}))
	t.Cleanup(backend.Close)

	s, hs := newHTTP(t, demoBody("", "", false, true, true, backend.URL))
	s.openFn = func(context.Context, string, string) (server.Source, func(), error) {
		return nil, nil, errors.New("no camera")
	}
	code, msg := call(t, http.MethodGet, hs.URL+"/stream/demo/channel/0/hls/live/index.m3u8?token=secret", "", "", "")
	if code != http.StatusUnauthorized || msg.Status != 0 || payloadString(t, msg) != "stream request unauthorized" {
		t.Fatalf("redirect %d %+v", code, msg)
	}
	if backendCalls.Load() != 1 {
		t.Fatalf("backend calls %d", backendCalls.Load())
	}
	if sinkCalls.Load() != 0 {
		t.Fatal("backend redirect was followed")
	}
}

func TestTokenNonOKAndBadJSONRefuse(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{name: "not 200", status: http.StatusForbidden, body: `{"status":"1"}`},
		{name: "bad json", status: http.StatusOK, body: `{"status":`},
		{name: "status not 1", status: http.StatusOK, body: `{"status":"0"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(backend.Close)
			s, hs := newHTTP(t, demoBody("", "", false, true, true, backend.URL))
			s.openFn = func(context.Context, string, string) (server.Source, func(), error) {
				return nil, nil, errors.New("no camera")
			}
			code, msg := call(t, http.MethodGet, hs.URL+"/stream/demo/channel/0/hls/live/index.m3u8?token=secret", "", "", "")
			if code != http.StatusUnauthorized || msg.Status != 0 || payloadString(t, msg) != "stream request unauthorized" {
				t.Fatalf("%s %d %+v", tc.name, code, msg)
			}
		})
	}
}

func demoBody(login, password string, httpAuth, demo, token bool, backend string) string {
	return `{
		"server": {
			"http_demo": ` + boolJSON(demo) + `,
			"http_port": ":8083",
			"http_login": ` + jsonString(login) + `,
			"http_password": ` + jsonString(password) + `,
			"http_auth": ` + boolJSON(httpAuth) + `,
			"token": {"enable": ` + boolJSON(token) + `, "backend": ` + jsonString(backend) + `}
		},
		"channel_defaults": {"on_demand": true, "audio": true},
		"streams": {"demo": {"name": "Demo", "channels": {"0": {"url": "rtsp://127.0.0.1/cam"}}}}
	}`
}

func boolJSON(v bool) string {
	if v {
		return "true"
	}
	return "false"
}

func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func newHTTP(t *testing.T, body string) (*Server, *httptest.Server) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.Open(path, func(cfg relay.Config) (relay.Source, error) {
		t.Errorf("dialed %s", cfg.URL)
		return nil, errors.New("dial")
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)
	s, err := New(cat, demoDir(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	hs := httptest.NewServer(s)
	t.Cleanup(hs.Close)
	return s, hs
}

func demoDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("caller")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "web")
	if _, err := os.Stat(filepath.Join(dir, "templates", "index.tmpl")); err != nil {
		t.Fatal(err)
	}
	return dir
}

type wire struct {
	Status  int             `json:"status"`
	Payload json.RawMessage `json:"payload"`
}

func call(t *testing.T, method, url, user, pass, body string) (int, wire) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if user != "" || pass != "" {
		req.SetBasicAuth(user, pass)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var msg wire
	if err := json.Unmarshal(raw, &msg); err != nil {
		if resp.StatusCode == http.StatusUnauthorized {
			return resp.StatusCode, wire{}
		}
		t.Fatalf("%s %s: %v body %s", method, url, err, raw)
	}
	if !bytesContains(raw, `"status"`) || !bytesContains(raw, `"payload"`) {
		t.Fatalf("json keys %s", raw)
	}
	return resp.StatusCode, msg
}

func payloadString(t *testing.T, msg wire) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(msg.Payload, &s); err != nil {
		t.Fatalf("payload %s: %v", msg.Payload, err)
	}
	return s
}

func bytesContains(b []byte, s string) bool {
	return strings.Contains(string(b), s)
}
