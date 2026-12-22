package server

import (
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

func TestMain(m *testing.M) {
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	os.Exit(m.Run())
}

const emptyConfig = `{"server": {}, "streams": {}}`

// TestSaveAfterEveryChange: every add, edit and delete, single or multi,
// is written to the -config file; reload and failed changes are not.
func TestSaveAfterEveryChange(t *testing.T) {
	e := newEnv(t, emptyConfig)
	steps := []struct{ method, path, body string }{
		{"POST", "/stream/a/add", `{"name":"A","channels":{"0":{"url":"rtsp://10.0.0.1/a","on_demand":true}}}`},
		{"POST", "/stream/a/edit", `{"name":"A2","channels":{"1":{"url":"rtsp://10.0.0.1/b","on_demand":true}}}`},
		{"POST", "/stream/a/channel/2/add", `{"url":"rtsp://10.0.0.1/c","on_demand":true}`},
		{"POST", "/stream/a/channel/2/edit", `{"url":"rtsp://10.0.0.1/d","on_demand":true,"audio":true}`},
		{"GET", "/stream/a/channel/1/delete", ""},
		{"POST", "/streams/multi/control/add", `{"streams":{"b":{"name":"B"},"c":{"name":"C"}}}`},
		{"POST", "/streams/multi/control/delete", `["b"]`},
		{"DELETE", "/stream/c/delete", ""},
		{"POST", "/stream/a/channel/2/delete", ""},
		{"DELETE", "/stream/a/channel/2/delete", ""}, // 404, nothing changes
		{"POST", "/stream/a/delete", ""},
	}
	for _, st := range steps {
		got := e.do(st.method, st.path, st.body)
		if got.code != http.StatusOK && got.code != http.StatusNotFound {
			t.Fatalf("%s %s: %d %s", st.method, st.path, got.code, got.body)
		}
		if saved, live := e.savedStreams(), e.reg.Streams(); !reflect.DeepEqual(noEmpty(saved), noEmpty(live)) {
			t.Errorf("%s %s: config.json %v, registry %v", st.method, st.path, saved, live)
		}
	}
	if len(e.reg.Streams()) != 0 {
		t.Errorf("streams left: %v", e.reg.Streams())
	}

	// reload changes nothing on disk
	e.do("POST", "/stream/r/add", `{"channels":{"0":{"url":"rtsp://10.0.0.1/r","on_demand":true}}}`)
	os.Remove(e.path)
	for _, p := range []string{"/stream/r/reload", "/stream/r/channel/0/reload"} {
		if got := e.do("GET", p, ""); got.code != http.StatusOK {
			t.Fatalf("%s: %d %s", p, got.code, got.body)
		}
	}
	if _, err := os.Stat(e.path); !os.IsNotExist(err) {
		t.Errorf("reload wrote config.json: %v", err)
	}
}

// noEmpty drops empty channel maps, which config.json leaves out.
func noEmpty(m map[string]config.Stream) map[string]config.Stream {
	for id, s := range m {
		if len(s.Channels) == 0 {
			s.Channels = nil
			m[id] = s
		}
	}
	return m
}

// TestSaveKeepsServerSettings: saving writes the server section and
// channel_defaults the process was started with.
func TestSaveKeepsServerSettings(t *testing.T) {
	e := newEnv(t, `{"server": {"http_port": ":9999", "http_login": "u", "http_password": "p", "token": {"enable": true, "backend": "http://auth/"}},
		"channel_defaults": {"on_demand": true}, "streams": {}}`)
	auth := []string{"Authorization", "Basic dTpw"} // u:p
	if got := e.do("POST", "/stream/a/add", `{"channels":{"0":{"url":"rtsp://h/x"}}}`, auth...); got.code != http.StatusOK {
		t.Fatalf("add: %d %s", got.code, got.body)
	}
	cfg, _, err := config.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.HTTPPort != ":9999" || cfg.Server.HTTPLogin != "u" || !cfg.Server.Token.Enable || cfg.ChannelDefaults == nil || !cfg.ChannelDefaults.OnDemand {
		t.Errorf("saved config lost settings: %+v %+v", cfg.Server, cfg.ChannelDefaults)
	}
	// channel_defaults are not written into the channel
	if cfg.Streams["a"].Channels["0"].OnDemand {
		t.Error("channel_defaults were saved into the channel")
	}
}

// TestSaveError: a failed save is a 500 in the envelope.
func TestSaveError(t *testing.T) {
	e := newEnv(t, emptyConfig)
	e.srv.opts.ConfigPath = e.path + ".missing-dir/config.json"
	got := e.do("POST", "/stream/a/add", `{"name":"A"}`)
	if st, p := envelope(t, got); got.code != http.StatusInternalServerError || st != 0 || p != "internal server error" {
		t.Errorf("got %d %s", got.code, got.body) // the path stays in the log
	}
}

// TestBodyLimit: a body over 1 MB is refused with 413.
func TestBodyLimit(t *testing.T) {
	e := newEnv(t, emptyConfig)
	big := `{"name":"` + strings.Repeat("x", maxBody) + `"}`
	got := e.do("POST", "/stream/a/add", big)
	if st, _ := envelope(t, got); got.code != http.StatusRequestEntityTooLarge || st != 0 {
		t.Errorf("got %d %.200s", got.code, got.body)
	}
	if _, found := e.reg.Stream("a"); found {
		t.Error("stream added")
	}
}

// TestPostNeedsJSON: a POST to the API without Content-Type
// application/json is 415, so a cross-site form cannot reach it.
func TestPostNeedsJSON(t *testing.T) {
	e := newEnv(t, emptyConfig)
	for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", "", "application/json-ish"} {
		got := e.do("POST", "/stream/a/add", `{"name":"A"}`, "Content-Type", ct)
		if st, p := envelope(t, got); got.code != http.StatusUnsupportedMediaType || st != 0 || p != errNotJSON.Error() {
			t.Errorf("Content-Type %q: %d %s", ct, got.code, got.body)
		}
	}
	// no Content-Type header at all
	req := httptest.NewRequest("POST", "/stream/a/add", strings.NewReader(`{"name":"A"}`))
	w := httptest.NewRecorder()
	e.srv.ServeHTTP(w, req)
	if _, set := req.Header["Content-Type"]; set || w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("no Content-Type header: %d %s", w.Code, w.Body)
	}
	if _, found := e.reg.Stream("a"); found {
		t.Error("stream added without Content-Type")
	}
	if got := e.do("POST", "/stream/a/add", `{"name":"A"}`, "Content-Type", "application/json; charset=utf-8"); got.code != http.StatusOK {
		t.Errorf("with charset: %d %s", got.code, got.body)
	}
	if got := e.do("GET", "/stream/a/delete", ""); got.code != http.StatusOK {
		t.Errorf("GET needs no Content-Type: %d", got.code)
	}
}

// TestWarnOneCredential: only one of http_login and http_password logs a
// warning at start.
func TestWarnOneCredential(t *testing.T) {
	var buf strings.Builder
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	newEnv(t, `{"server": {"http_password": "p"}, "streams": {}}`)
	if !strings.Contains(buf.String(), "only one of http_login and http_password") {
		t.Errorf("no warning: %q", buf.String())
	}
	buf.Reset()
	newEnv(t, `{"server": {"http_login": "u", "http_password": "p"}, "streams": {}}`)
	if strings.Contains(buf.String(), "only one") {
		t.Errorf("warning with both set: %q", buf.String())
	}
}

// TestURLWithQueryRoundTrip: a URL with ? and & goes through the API, the
// saved file and a new start unchanged (issues #473, #367).
func TestURLWithQueryRoundTrip(t *testing.T) {
	const raw = "rtsp://admin:pa&ss@192.168.1.10:554/cam/realmonitor?channel=1&subtype=0&x=<1>"
	const masked = "rtsp://admin:***@192.168.1.10:554/cam/realmonitor?channel=1&subtype=0&x=<1>"
	e := newEnv(t, emptyConfig)
	body := `{"name":"n","channels":{"0":{"url":"` + raw + `","on_demand":true}}}`
	if got := e.do("POST", "/stream/cam/add", body); got.code != http.StatusOK {
		t.Fatalf("add: %d %s", got.code, got.body)
	}
	if got := e.do("POST", "/stream/cam/channel/1/add", `{"url":"`+raw+`","on_demand":true}`); got.code != http.StatusOK {
		t.Fatalf("channel add: %d %s", got.code, got.body)
	}

	file := readFile(t, e.path)
	if !strings.Contains(file, raw) {
		t.Errorf("config.json does not hold the URL as typed:\n%s", file)
	}
	for _, p := range []string{"/streams", "/stream/cam/info", "/stream/cam/channel/0/info"} {
		got := e.do("GET", p, "")
		if !strings.Contains(got.body, `"url": "`+masked+`"`) {
			t.Errorf("%s does not show the URL intact (masked): %s", p, got.body)
		}
	}

	// edit with the masked URL keeps the password
	if got := e.do("POST", "/stream/cam/channel/0/edit", `{"url":"`+masked+`","on_demand":true}`); got.code != http.StatusOK {
		t.Fatalf("edit: %d %s", got.code, got.body)
	}
	if got := e.reg.Streams()["cam"].Channels["0"].URL; got != raw {
		t.Errorf("after edit url = %q, want %q", got, raw)
	}

	// a new process reads the saved file and shows the same
	e2 := newEnv(t, file)
	if got := e2.reg.Streams()["cam"].Channels["0"].URL; got != raw {
		t.Errorf("reloaded url = %q, want %q", got, raw)
	}
	if got := e2.do("GET", "/stream/cam/channel/1/info", ""); !strings.Contains(got.body, masked) {
		t.Errorf("reloaded info: %s", got.body)
	}
}

// TestPasswordMask covers owner decision 6 through the API.
func TestPasswordMask(t *testing.T) {
	e := newEnv(t, `{"streams": {"s": {"channels": {
		"0": {"url": "rtsp://user:secret@cam/live?a=1&b=2", "on_demand": true},
		"1": {"url": "rtsp://user:secret@cam/sub", "on_demand": true}}}}}`)
	got := e.do("GET", "/streams", "")
	if strings.Contains(got.body, "secret") {
		t.Errorf("password in /streams: %s", got.body)
	}
	for _, p := range []string{"/stream/s/info", "/stream/s/channel/0/info"} {
		if got := e.do("GET", p, ""); strings.Contains(got.body, "secret") || !strings.Contains(got.body, "user:***@cam") {
			t.Errorf("%s: %s", p, got.body)
		}
	}

	url := func(n string) string { return e.reg.Streams()["s"].Channels[n].URL }
	edit := func(body string) {
		t.Helper()
		if got := e.do("POST", "/stream/s/edit", body); got.code != http.StatusOK {
			t.Fatalf("edit: %d %s", got.code, got.body)
		}
	}
	// stream edit: *** keeps, no password with the same user/host/path keeps
	edit(`{"channels": {"0": {"url": "rtsp://user:***@cam/live?a=1&b=2"}, "1": {"url": "rtsp://user@cam/sub"}}}`)
	if url("0") != "rtsp://user:secret@cam/live?a=1&b=2" || url("1") != "rtsp://user:secret@cam/sub" {
		t.Errorf("password lost: %q %q", url("0"), url("1"))
	}
	// a new password replaces
	edit(`{"channels": {"0": {"url": "rtsp://user:new@cam/live?a=1&b=2"}, "1": {"url": "rtsp://user:***@cam/sub"}}}`)
	if url("0") != "rtsp://user:new@cam/live?a=1&b=2" || url("1") != "rtsp://user:secret@cam/sub" {
		t.Errorf("not replaced: %q %q", url("0"), url("1"))
	}
	// the stored password does not go to another host: 400, nothing changes
	for _, body := range []string{
		`{"channels": {"0": {"url": "rtsp://user:***@evil/live"}, "1": {"url": "rtsp://user:***@cam/sub"}}}`,
		`{"channels": {"0": {"url": "rtsp://user:new@cam/live?a=1&b=2"}, "1": {"url": "rtsp://user@evil/sub"}}}`,
	} {
		got := e.do("POST", "/stream/s/edit", body)
		if _, p := envelope(t, got); got.code != http.StatusBadRequest || !strings.Contains(p.(string), "password required for a new address") {
			t.Errorf("edit to another host: %d %s", got.code, got.body)
		}
	}
	if got := e.do("POST", "/stream/s/channel/1/edit", `{"url": "rtsps://user:***@cam/sub"}`); got.code != http.StatusBadRequest {
		t.Errorf("channel edit rtsp to rtsps: %d %s", got.code, got.body)
	}
	if url("1") != "rtsp://user:secret@cam/sub" || strings.Contains(e.reg.Streams()["s"].Channels["0"].URL, "evil") {
		t.Errorf("refused edit changed the stream: %v", e.reg.Streams()["s"])
	}
	// channel edit: *** keeps
	if got := e.do("POST", "/stream/s/channel/0/edit", `{"url": "rtsp://user:***@cam/live?a=1&b=2&c=3"}`); got.code != http.StatusOK {
		t.Fatalf("channel edit: %d %s", got.code, got.body)
	}
	if url("0") != "rtsp://user:new@cam/live?a=1&b=2&c=3" {
		t.Errorf("channel edit: %q", url("0"))
	}
	if saved := e.savedStreams()["s"].Channels["0"].URL; saved != "rtsp://user:new@cam/live?a=1&b=2&c=3" {
		t.Errorf("saved %q", saved)
	}
}

func TestMaskURL(t *testing.T) {
	for in, want := range map[string]string{
		"rtsp://u:p@h/x":          "rtsp://u:***@h/x",
		"rtsp://u:p@ss@h:554/x?a": "rtsp://u:***@h:554/x?a",
		// an @ in the query after a password hides more than the password
		// (the rule is: up to the last @), never less; edit puts it back
		"rtsp://u:p@h:554/x?a=1&b=@2":            "rtsp://u:***@2",
		"rtsp://admin:pa/ss@10.0.0.1/s":          "rtsp://admin:***@10.0.0.1/s",
		"rtsp://admin:pa#ss@10.0.0.1/s":          "rtsp://admin:***@10.0.0.1/s",
		"rtsp://admin:pa?ss@10.0.0.1/s":          "rtsp://admin:***@10.0.0.1/s",
		"rtsp://u@h/x":                           "rtsp://u@h/x",
		"rtsp://u:@h/x":                          "rtsp://u:@h/x",
		"rtsp://h/x?user=a/b@c":                  "rtsp://h/x?user=a/b@c",
		"rtsp://u@h/x?mail=a/b@c":                "rtsp://u@h/x?mail=a/b@c",
		"srt://h:9000?passphrase=x":              "srt://h:9000?passphrase=x",
		"rtsp://h/x?user=admin&password=s3&ch=1": "rtsp://h/x?user=admin&password=***&ch=1",
		"rtsp://h/x?PWD=s3#f":                    "rtsp://h/x?PWD=***#f",
		"rtsp://u:p@h/x?pass=s3&pass=":           "rtsp://u:***@h/x?pass=***&pass=",
		"not a url":                              "not a url",
		"":                                       "",
	} {
		if got := maskURL(in); got != want {
			t.Errorf("maskURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeepPassword(t *testing.T) {
	const old = "rtsp://u:p@h:554/x?a=1"
	for _, tc := range []struct{ in, old, want string }{
		{"rtsp://u:***@h:554/x?a=1", old, old},
		{"rtsp://u:***@h:554/y?b=2", old, "rtsp://u:p@h:554/y?b=2"}, // path and query may change
		{"rtsp://u@h:554/x?a=2", old, "rtsp://u:p@h:554/x?a=2"},
		{"rtsp://u:@h:554/x", old, "rtsp://u:p@h:554/x"},
		{"RTSP://u:***@H:554/x", old, "RTSP://u:p@H:554/x"},
		{"rtsp://u:q@h2/x", old, "rtsp://u:q@h2/x"}, // a new password goes anywhere
		{"rtsp://h2/x", old, "rtsp://h2/x"},         // no credentials
		{"rtsp://v@h/x", "rtsp://h/x", "rtsp://v@h/x"},
		{"rtsp://admin:***@10.0.0.1/s", "rtsp://admin:pa/ss@10.0.0.1/s", "rtsp://admin:pa/ss@10.0.0.1/s"},
		{"rtsp://admin:***@10.0.0.1/s", "rtsp://admin:pa#ss@10.0.0.1/s", "rtsp://admin:pa#ss@10.0.0.1/s"},
		{"rtsp://admin:***@10.0.0.1/s", "rtsp://admin:pa?ss@10.0.0.1/s", "rtsp://admin:pa?ss@10.0.0.1/s"},
		{"rtsp://u:***@2", "rtsp://u:p@h:554/x?a=1&b=@2", "rtsp://u:p@h:554/x?a=1&b=@2"},
		{"rtsp://h/x?user=a&password=***", "rtsp://h/x?user=a&password=s3", "rtsp://h/x?user=a&password=s3"},
		{"rtsp://h/y?pwd=***&ch=2", "rtsp://h/x?ch=1&PWD=s3", "rtsp://h/y?pwd=s3&ch=2"},
	} {
		got, err := keepPassword(tc.in, tc.old)
		if err != nil || got != tc.want {
			t.Errorf("keepPassword(%q, %q) = %q, %v, want %q", tc.in, tc.old, got, err, tc.want)
		}
	}
	for _, tc := range []struct{ in, old string }{
		{"rtsp://u:***@h2/y", old},         // another host
		{"rtsp://u:***@h:8554/x?a=1", old}, // another port
		{"rtsp://v:***@h:554/x?a=1", old},  // another user
		{"rtsps://u:***@h:554/x?a=1", old}, // rtsp to rtsps
		{"rtsp://u@h2:554/x", old},         // missing password, another host
		{"rtsp://u:***@h/x", "rtsp://h/x"}, // nothing stored
		{"rtsp://h2/x?password=***", "rtsp://h/x?password=s3"},
		{"rtsp://h/x?password=***", "rtsp://h/x"}, // nothing stored
	} {
		if got, err := keepPassword(tc.in, tc.old); err != errPasswordRequired {
			t.Errorf("keepPassword(%q, %q) = %q, %v, want errPasswordRequired", tc.in, tc.old, got, err)
		}
	}
}

// TestValidation: the API checks a stream and a channel as config.Normalize
// does and answers 400 in the envelope; nothing changes.
func TestValidation(t *testing.T) {
	e := newEnv(t, `{"streams": {"s": {"channels": {"0": {"url": "rtsp://h/x", "on_demand": true}}}}}`)
	before := e.reg.Streams()
	file := readFile(t, e.path)
	for _, st := range []struct{ method, path, body, want string }{
		{"POST", "/stream/a/add", `{"channels":{"0":{"name":"x"}}}`, `config: stream "a" channel "0" has no url`},
		{"POST", "/stream/a/add", `{"channels":{"0":{"url":"rtsp://h","max_viewers":-1}}}`, `config: stream "a" channel "0": max_viewers must not be negative`},
		{"POST", "/stream/%20/add", `{}`, "config: stream with empty id"},
		{"POST", "/stream/s/edit", `{"channels":{"0":{"url":" "}}}`, `config: stream "s" channel "0" has no url`},
		{"POST", "/stream/s/channel/1/add", `{"on_demand":true}`, `config: stream "s" channel "1" has no url`},
		{"POST", "/stream/s/channel/0/edit", `{"url":""}`, `config: stream "s" channel "0" has no url`},
		{"POST", "/stream/s/channel/0/edit", `{"url":"rtsp://h", "max_viewers": -2}`, `config: stream "s" channel "0": max_viewers must not be negative`},
		{"POST", "/stream/s/channel/0/edit", `{"url": 5}`, ""},
	} {
		got := e.do(st.method, st.path, st.body)
		status, payload := envelope(t, got)
		if got.code != http.StatusBadRequest || status != 0 {
			t.Errorf("%s %s %s: %d %s", st.method, st.path, st.body, got.code, got.body)
		}
		if st.want != "" && payload != st.want {
			t.Errorf("%s %s: payload %q, want %q", st.method, st.path, payload, st.want)
		}
	}
	if !reflect.DeepEqual(e.reg.Streams(), before) {
		t.Errorf("registry changed: %v", e.reg.Streams())
	}
	if readFile(t, e.path) != file {
		t.Error("config.json changed")
	}

	// multi add: the bad stream fails, the good one is added
	got := e.do("POST", "/streams/multi/control/add", `{"streams":{"ok":{"name":"ok"},"bad":{"channels":{"0":{}}}}}`)
	status, payload := envelope(t, got)
	if got.code != http.StatusOK || status != 0 {
		t.Fatalf("multi: %d %s", got.code, got.body)
	}
	p := payload.(map[string]any)
	if p["ok"].(map[string]any)["status"] != 1.0 || p["bad"].(map[string]any)["payload"] != `config: stream "bad" channel "0" has no url` {
		t.Errorf("multi payload %v", p)
	}
	if ids := slices.Sorted(maps.Keys(e.savedStreams())); !slices.Equal(ids, []string{"ok", "s"}) {
		t.Errorf("saved streams %v", ids)
	}
}

// TestStatusInfoCodec: a connected channel has status 1, viewers, bitrate
// and its codecs.
func TestStatusInfoCodec(t *testing.T) {
	e := newEnv(t, `{"streams": {"s": {"channels": {"0": {"url": "fake://cam"}, "1": {"url": "rtsp://down/x"}}}}}`)
	eventually(t, "channel online", func() bool {
		_, p := envelope(t, e.do("GET", "/stream/s/channel/0/info", ""))
		return p.(map[string]any)["status"] == 1.0
	})
	_, p := envelope(t, e.do("GET", "/stream/s/channel/0/info", ""))
	info := p.(map[string]any)
	if info["bitrate"] != 4000.0 || info["viewers"] != 0.0 {
		t.Errorf("info %v", info)
	}
	eventually(t, "last_error", func() bool {
		_, p := envelope(t, e.do("GET", "/stream/s/info", ""))
		ch := p.(map[string]any)["channels"].(map[string]any)["1"].(map[string]any)
		return ch["last_error"] == errRefused.Error() && ch["status"] == nil
	})
	_, p = envelope(t, e.do("GET", "/streams", ""))
	ch := p.(map[string]any)["s"].(map[string]any)["channels"].(map[string]any)["0"].(map[string]any)
	if ch["status"] != 1.0 || ch["viewers"] != nil {
		t.Errorf("/streams channel %v", ch)
	}

	got := e.do("GET", "/stream/s/channel/0/codec", "")
	status, payload := envelope(t, got)
	if got.code != http.StatusOK || status != 1 {
		t.Fatalf("codec: %d %s", got.code, got.body)
	}
	c := payload.([]any)[0].(map[string]any)
	if c["SPSInfo"].(map[string]any)["Width"] != 640.0 || c["Record"] == nil {
		t.Errorf("codec payload %v", c)
	}
}

// TestDeleteMethods: delete answers to GET as in master and to POST and
// DELETE (plan 1.4).
func TestDeleteMethods(t *testing.T) {
	e := newEnv(t, emptyConfig)
	for _, m := range []string{"GET", "POST", "DELETE"} {
		e.do("POST", "/stream/a/add", `{"channels":{"0":{"url":"rtsp://h/x","on_demand":true}}}`)
		if got := e.do(m, "/stream/a/channel/0/delete", ""); got.code != http.StatusOK {
			t.Errorf("%s channel delete: %d %s", m, got.code, got.body)
		}
		if got := e.do(m, "/stream/a/delete", ""); got.code != http.StatusOK {
			t.Errorf("%s delete: %d %s", m, got.code, got.body)
		}
	}
	if got := e.do("PUT", "/stream/a/delete", ""); got.code != http.StatusNotFound {
		t.Errorf("PUT delete: %d", got.code)
	}
}

// TestErrorsAreJSON: unknown routes and panics answer in the envelope.
func TestErrorsAreJSON(t *testing.T) {
	e := newEnv(t, emptyConfig)
	got := e.do("GET", "/no/such/route", "")
	if st, p := envelope(t, got); got.code != http.StatusNotFound || st != 0 || p != "not found" {
		t.Errorf("unknown route: %d %s", got.code, got.body)
	}
	e.srv.api("GET /panic", func(http.ResponseWriter, *http.Request) { panic("boom") })
	got = e.do("GET", "/panic", "")
	if st, _ := envelope(t, got); got.code != http.StatusInternalServerError || st != 0 {
		t.Errorf("panic: %d %s", got.code, got.body)
	}
}

// An empty channel map is omitted when saved. Adding the first channel
// must also work after reloading the resulting file (issue 308).
func TestFirstChannelAfterRestart(t *testing.T) {
	e := newEnv(t, emptyConfig)
	if got := e.do("POST", "/stream/demo1/add", `{"name":"demo1","channels":{}}`); got.code != http.StatusOK {
		t.Fatal(got.body)
	}
	saved, err := os.ReadFile(e.path)
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []*testEnv{e, newEnv(t, string(saved))} {
		if got := env.do("POST", "/stream/demo1/channel/1/add", `{"url":"rtsp://camera/live","on_demand":true}`); got.code != http.StatusOK {
			t.Fatal(got.body)
		}
		if env.savedStreams()["demo1"].Channels["1"].URL != "rtsp://camera/live" {
			t.Fatal("missing saved channel")
		}
	}
}
