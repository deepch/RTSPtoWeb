package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/onvif"
	"github.com/deepch/RTSPtoWeb/internal/onvif/onviftest"
)

const camPassword = "onvif-pw-5521"

// onvifConfig is a stream "cam" whose channel 0 has an onvif section on
// host and channel 1 has none.
func onvifConfig(host, server string) string {
	return `{"server": {` + server + `}, "streams": {"cam": {"channels": {
		"0": {"url": "rtsp://admin:rtsp-pw@10.0.0.1/a", "on_demand": true,
		      "onvif": {"host": "` + host + `", "user": "admin", "password": "` + camPassword + `"}},
		"1": {"url": "rtsp://10.0.0.1/b", "on_demand": true}}}}}`
}

func TestONVIFPasswordMasked(t *testing.T) {
	e := newEnv(t, onvifConfig("10.0.0.9", ""))
	for _, path := range []string{"/streams", "/stream/cam/info", "/stream/cam/channel/0/info"} {
		got := e.do("GET", path, "")
		if got.code != http.StatusOK {
			t.Fatalf("%s: %d %s", path, got.code, got.body)
		}
		if strings.Contains(got.body, camPassword) {
			t.Fatalf("%s: password in answer: %s", path, got.body)
		}
		if !strings.Contains(got.body, `"onvif": {`) || !strings.Contains(got.body, `"password": "***"`) || !strings.Contains(got.body, `"host": "10.0.0.9"`) {
			t.Fatalf("%s: onvif section missing or not masked: %s", path, got.body)
		}
	}
}

func TestONVIFPasswordKeptOnEdit(t *testing.T) {
	e := newEnv(t, onvifConfig("10.0.0.9", ""))
	stored := func() *config.ONVIF { return e.savedStreams()["cam"].Channels["0"].ONVIF }

	for _, pw := range []string{`"***"`, `""`} {
		body := `{"url":"rtsp://admin:***@10.0.0.1/a","on_demand":true,"onvif":{"host":"10.0.0.9","user":"admin","password":` + pw + `}}`
		if got := e.do("POST", "/stream/cam/channel/0/edit", body); got.code != http.StatusOK {
			t.Fatalf("edit with %s: %d %s", pw, got.code, got.body)
		}
		if o := stored(); o == nil || o.Password != camPassword {
			t.Fatalf("edit with %s: stored %+v", pw, o)
		}
	}
	// The same through stream edit, the device URL form of the same host.
	body := `{"channels":{"0":{"url":"rtsp://admin:***@10.0.0.1/a","on_demand":true,"onvif":{"host":"http://10.0.0.9/onvif/device_service","user":"admin","password":"***"}}}}`
	if got := e.do("POST", "/stream/cam/edit", body); got.code != http.StatusOK {
		t.Fatalf("stream edit: %d %s", got.code, got.body)
	}
	if o := stored(); o.Password != camPassword || o.Host != "http://10.0.0.9/onvif/device_service" {
		t.Fatalf("stream edit: stored %+v", o)
	}
	// *** for another host or user is refused: the stored password never
	// goes to a host the client chose.
	for _, onv := range []string{
		`{"host":"10.0.0.66","user":"admin","password":"***"}`,
		`{"host":"10.0.0.9","user":"other","password":"***"}`,
	} {
		body := `{"url":"rtsp://admin:***@10.0.0.1/a","on_demand":true,"onvif":` + onv + `}`
		if got := e.do("POST", "/stream/cam/channel/0/edit", body); got.code != http.StatusBadRequest {
			t.Fatalf("edit %s: %d %s", onv, got.code, got.body)
		}
	}
	if o := stored(); o.Password != camPassword {
		t.Fatalf("refused edit changed the password: %+v", o)
	}
	// A new password is taken; the onvif section can be removed.
	body = `{"url":"rtsp://admin:***@10.0.0.1/a","on_demand":true,"onvif":{"host":"10.0.0.66","user":"admin","password":"new-pw"}}`
	if got := e.do("POST", "/stream/cam/channel/0/edit", body); got.code != http.StatusOK {
		t.Fatalf("new password: %d %s", got.code, got.body)
	}
	if o := stored(); o.Password != "new-pw" || o.Host != "10.0.0.66" {
		t.Fatalf("new password: stored %+v", o)
	}
	if got := e.do("POST", "/stream/cam/channel/0/edit", `{"url":"rtsp://admin:***@10.0.0.1/a","on_demand":true}`); got.code != http.StatusOK {
		t.Fatalf("remove: %d %s", got.code, got.body)
	}
	if o := stored(); o != nil {
		t.Fatalf("onvif not removed: %+v", o)
	}
	// A bad host is a 400.
	body = `{"url":"rtsp://10.0.0.1/a","onvif":{"host":"admin:pw@10.0.0.9"}}`
	if got := e.do("POST", "/stream/cam/channel/2/add", body); got.code != http.StatusBadRequest {
		t.Fatalf("bad host: %d %s", got.code, got.body)
	}
}

func TestKeepONVIFPassword(t *testing.T) {
	old := &config.ONVIF{Host: "10.0.0.9", User: "admin", Password: "pw"}
	for _, tc := range []struct {
		sent    *config.ONVIF
		old     *config.ONVIF
		want    string
		refused bool
	}{
		{nil, old, "", false},
		{&config.ONVIF{Host: "10.0.0.9", User: "admin", Password: "***"}, old, "pw", false},
		{&config.ONVIF{Host: "10.0.0.9", User: "admin"}, old, "pw", false},
		{&config.ONVIF{Host: "10.0.0.9", User: "admin", Password: "x"}, old, "x", false},
		{&config.ONVIF{Host: "10.0.0.10", User: "admin", Password: "***"}, old, "", true},
		{&config.ONVIF{Host: "10.0.0.9:8080", User: "admin", Password: "***"}, old, "", true},
		{&config.ONVIF{Host: "10.0.0.10", User: "admin"}, old, "", false},
		{&config.ONVIF{Host: "10.0.0.9", User: "admin", Password: "***"}, nil, "", true},
	} {
		got, err := keepONVIFPassword(tc.sent, tc.old)
		if tc.refused {
			if !errors.Is(err, errPasswordRequired) {
				t.Errorf("%+v: err %v, want refused", tc.sent, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%+v: %v", tc.sent, err)
			continue
		}
		if tc.sent == nil {
			if got != nil {
				t.Errorf("nil: got %+v", got)
			}
			continue
		}
		if got.Password != tc.want || got == tc.sent {
			t.Errorf("%+v: password %q, want %q", tc.sent, got.Password, tc.want)
		}
	}
}

func TestONVIFProfiles(t *testing.T) {
	cam := onviftest.New(t)
	e := newEnv(t, onvifConfig(cam.Host(), ""))
	got := e.do("POST", "/onvif/profiles", `{"host":"`+cam.Host()+`","user":"admin","password":"`+camPassword+`"}`)
	st, payload := envelope(t, got)
	if got.code != http.StatusOK || st != 1 {
		t.Fatalf("%d %s", got.code, got.body)
	}
	list, _ := payload.([]any)
	if len(list) != 2 {
		t.Fatalf("payload %v", payload)
	}
	first := list[0].(map[string]any)
	if first["token"] != "main" || first["uri"] != "rtsp://"+cam.Host()+"/Streaming/Channels/101?a=1&b=2" {
		t.Fatalf("profile %v", first)
	}
	if strings.Contains(got.body, camPassword) {
		t.Fatal("password in answer")
	}

	// The stored password of a channel, for the same host and user.
	got = e.do("POST", "/onvif/profiles", `{"host":"`+cam.Host()+`","user":"admin","password":"***","stream":"cam","channel":"0"}`)
	if got.code != http.StatusOK {
		t.Fatalf("stored password: %d %s", got.code, got.body)
	}
	for _, body := range []string{
		`{"host":"10.0.0.66","user":"admin","password":"***","stream":"cam","channel":"0"}`, // another host
		`{"host":"` + cam.Host() + `","user":"admin","password":"***"}`,                     // nothing stored
		`{"host":"admin:pw@` + cam.Host() + `"}`,                                            // user information
		`{"host":"file:///etc/passwd"}`,
		`{"host":""}`,
		`not json`,
	} {
		if got := e.do("POST", "/onvif/profiles", body); got.code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, got.code, got.body)
		}
	}
	// A camera that refuses: 502, a fixed text, no password.
	cam.Set(func(c *onviftest.Cam) { c.Refuse = true })
	got = e.do("POST", "/onvif/profiles", `{"host":"`+cam.Host()+`","user":"admin","password":"`+camPassword+`"}`)
	if st, p := envelope(t, got); got.code != http.StatusBadGateway || st != 0 || p != "camera refused the credentials" {
		t.Fatalf("refused: %d %s", got.code, got.body)
	}
}

func TestONVIFProfilesTimeout(t *testing.T) {
	e := newEnv(t, emptyConfig, func(o *Options) { o.ONVIF.Camera.Timeout = 200 * time.Millisecond })
	start := time.Now()
	got := e.do("POST", "/onvif/profiles", `{"host":"192.0.2.1"}`)
	if got.code != http.StatusBadGateway || time.Since(start) > 3*time.Second {
		t.Fatalf("%d %s after %v", got.code, got.body, time.Since(start))
	}
}

func TestONVIFDiscover(t *testing.T) {
	release := make(chan struct{})
	var mu sync.Mutex
	calls := 0
	e := newEnv(t, onvifConfig("192.0.2.15:8080", `"http_login":"u","http_password":"p"`), func(o *Options) {
		o.ONVIF.Discover = func(ctx context.Context) ([]onvif.Camera, error) {
			mu.Lock()
			calls++
			n := calls
			mu.Unlock()
			if n == 1 {
				<-release
			}
			return []onvif.Camera{{Name: "Gate", Address: "192.0.2.15", XAddr: "http://192.0.2.15/onvif/device_service"}}, nil
		}
	})
	auth := []string{"Authorization", "Basic dTpw"}
	if got := e.do("POST", "/onvif/discover", "{}"); got.code != http.StatusUnauthorized {
		t.Fatalf("without Basic Auth: %d", got.code)
	}
	if got := e.do("POST", "/onvif/discover", "", append(auth, "Content-Type", "text/plain")...); got.code != http.StatusUnsupportedMediaType {
		t.Fatalf("without JSON: %d", got.code)
	}

	done := make(chan response)
	go func() { done <- e.do("POST", "/onvif/discover", "{}", auth...) }()
	eventually(t, "first discovery runs", func() bool { mu.Lock(); defer mu.Unlock(); return calls == 1 })
	if got := e.do("POST", "/onvif/discover", "{}", auth...); got.code != http.StatusTooManyRequests {
		t.Fatalf("second discovery: %d %s", got.code, got.body)
	}
	close(release)
	got := <-done
	st, payload := envelope(t, got)
	if got.code != http.StatusOK || st != 1 {
		t.Fatalf("%d %s", got.code, got.body)
	}
	var cams []onvif.Camera
	raw, _ := json.Marshal(payload)
	json.Unmarshal(raw, &cams)
	if !strings.Contains(got.body, `"added": true`) || strings.Contains(got.body, camPassword) || len(cams) != 1 || cams[0].Name != "Gate" || cams[0].XAddr != "http://192.0.2.15/onvif/device_service" {
		t.Fatalf("cameras %s", got.body)
	}
}

func TestONVIFDiscoverEmpty(t *testing.T) {
	disabled := newEnv(t, emptyConfig, func(o *Options) {
		o.ONVIF.Discover = func(context.Context) ([]onvif.Camera, error) { t.Fatal("unconfigured search started"); return nil, nil }
	})
	if got := disabled.do("POST", "/onvif/discover", "{}"); got.code != 403 {
		t.Fatal(got.code)
	}
	e := newEnv(t, `{"server":{"http_login":"u","http_password":"p"},"streams":{}}`, func(o *Options) {
		o.ONVIF.Discover = func(context.Context) ([]onvif.Camera, error) { return nil, nil }
	})
	if got := e.do("POST", "/onvif/discover", "", "Authorization", "Basic dTpw"); got.code != http.StatusOK || !strings.Contains(got.body, `"payload": []`) {
		t.Fatalf("%d %s", got.code, got.body)
	}
}

func TestPoster(t *testing.T) {
	cam := onviftest.New(t)
	e := newEnv(t, onvifConfig(cam.Host(), ""))
	got := e.do("GET", "/stream/cam/channel/0/poster.jpg", "")
	if got.code != http.StatusOK || got.header.Get("Content-Type") != "image/jpeg" || got.body != string(onviftest.JPEG) {
		t.Fatalf("%d %q %q", got.code, got.header.Get("Content-Type"), got.body)
	}
	if got.header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q", got.header.Get("Cache-Control"))
	}
	for path, code := range map[string]int{
		"/stream/cam/channel/1/poster.jpg":  http.StatusNotFound, // no onvif section
		"/stream/cam/channel/9/poster.jpg":  http.StatusNotFound,
		"/stream/none/channel/0/poster.jpg": http.StatusNotFound,
	} {
		got := e.do("GET", path, "")
		if st, _ := envelope(t, got); got.code != code || st != 0 {
			t.Errorf("%s: %d %s", path, got.code, got.body)
		}
	}
}

func TestPosterNoSSRF(t *testing.T) {
	cam := onviftest.New(t)
	other := onviftest.NewOther(t)
	cam.SnapshotURI = other.URL("/internal/secret")
	e := newEnv(t, onvifConfig(cam.Host(), ""))
	got := e.do("GET", "/stream/cam/channel/0/poster.jpg", "")
	if st, p := envelope(t, got); got.code != http.StatusBadGateway || st != 0 || p != onvif.ErrOffHost.Error() {
		t.Fatalf("%d %s", got.code, got.body)
	}
	if other.Count() != 0 {
		t.Fatal("the snapshot URI on another host was fetched")
	}
	if strings.Contains(got.body, camPassword) || strings.Contains(got.body, "secret") {
		t.Fatalf("answer leaks: %s", got.body)
	}
}

func TestPosterSizeLimit(t *testing.T) {
	cam := onviftest.New(t)
	cam.Image = append(append([]byte{}, onviftest.JPEG[:20]...), make([]byte, 32<<10)...)
	e := newEnv(t, onvifConfig(cam.Host(), ""), func(o *Options) { o.ONVIF.Camera.Limit = 8 << 10 })
	got := e.do("GET", "/stream/cam/channel/0/poster.jpg", "")
	if st, p := envelope(t, got); got.code != http.StatusBadGateway || st != 0 || p != onvif.ErrTooLarge.Error() {
		t.Fatalf("%d %s", got.code, got.body)
	}
}

func TestPosterToken(t *testing.T) {
	cam := onviftest.New(t)
	b := newTokenBackend(t)
	e := newEnv(t, onvifConfig(cam.Host(), `"token": {"enable": true, "backend": "`+b.URL+`"}`))
	b.set(`{"status":"0"}`, 0)
	if got := e.do("GET", "/stream/cam/channel/0/poster.jpg", ""); got.code != http.StatusUnauthorized {
		t.Fatalf("refused token: %d %s", got.code, got.body)
	}
	if cam.Count("GetSnapshotUri") != 0 {
		t.Fatal("camera called before the token check")
	}
	b.set(`{"status":"1"}`, 0)
	if got := e.do("GET", "/stream/cam/channel/0/poster.jpg?token=abc", ""); got.code != http.StatusOK {
		t.Fatalf("allowed token: %d %s", got.code, got.body)
	}
	req, _, _ := b.last()
	if want := (tokenRequest{Proto: ProtoPoster, Stream: "cam", Channel: "0", Token: "abc", IP: "192.0.2.1"}); req != want {
		t.Fatalf("backend got %+v, want %+v", req, want)
	}
}

func TestPostersBusy(t *testing.T) {
	cam := onviftest.New(t)
	cam.Delay = time.Second
	e := newEnv(t, onvifConfig(cam.Host(), ""))
	var wg sync.WaitGroup
	for range maxPosters {
		wg.Add(1)
		go func() { defer wg.Done(); e.do("GET", "/stream/cam/channel/0/poster.jpg", "") }()
	}
	eventually(t, "posters running", func() bool { return len(e.srv.onvif.posters) == maxPosters })
	if got := e.do("GET", "/stream/cam/channel/0/poster.jpg", ""); got.code != http.StatusTooManyRequests {
		t.Fatalf("%d %s", got.code, got.body)
	}
	wg.Wait()
}

func TestDiscoveryCancellation(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	e := newEnv(t, `{"server":{"http_login":"u","http_password":"p"},"streams":{}}`, func(o *Options) {
		o.ONVIF.Discover = func(ctx context.Context) ([]onvif.Camera, error) {
			close(started)
			select {
			case <-ctx.Done():
				close(stopped)
			case <-time.After(4 * time.Second):
			}
			return nil, ctx.Err()
		}
	})
	if r := e.do("POST", "/onvif/discover", "{}", "Authorization", "Basic dTpw", "Sec-Fetch-Site", "cross-site"); r.code != 403 {
		t.Fatal(r.code)
	}
	ts := httptest.NewServer(e.srv)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", ts.URL+"/onvif/discover", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	req.SetBasicAuth("u", "p")
	req.Header.Set("Content-Type", "application/json")
	go func() {
		select {
		case <-started:
			cancel()
		case <-ctx.Done():
		}
	}()
	if res, err := ts.Client().Do(req); err == nil {
		res.Body.Close()
		t.Fatal("request was not cancelled")
	}
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("discovery continued after cancellation")
	}
}

func TestPosterSnapshotURIErrors(t *testing.T) {
	for _, tc := range []struct{ name, uri, want string }{
		{"blank", "  ", "camera returned an empty snapshot URI"},
		{"malformed", "http://operator:secret@CAMERA/%zz?token=private", onvif.ErrOffHost.Error()},
		{"unsupported scheme", "rtsp://operator:secret@CAMERA/private", onvif.ErrOffHost.Error()},
		{"userinfo", "http://operator:secret@CAMERA/private", onvif.ErrOffHost.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := onviftest.New(t)
			c.SnapshotURI = strings.Replace(tc.uri, "CAMERA", c.Host(), 1)
			e := newEnv(t, onvifConfig(c.Host(), ""))
			got := e.do("GET", "/stream/cam/channel/0/poster.jpg", "")
			if st, p := envelope(t, got); got.code != http.StatusBadGateway || st != 0 || p != tc.want {
				t.Fatalf("unexpected camera error response: HTTP %d, status %d", got.code, st)
			}
			if c.Count("GetSnapshotUri") != 1 || c.Count("SnapshotGET") != 0 {
				t.Fatal("unexpected snapshot requests")
			}
		})
	}
}
