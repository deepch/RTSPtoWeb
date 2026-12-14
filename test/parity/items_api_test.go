//go:build parity

package parity

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

const deadURL = "rtsp://127.0.0.1:1/dead"

type apiRow struct {
	name   string
	method string
	path   string
	body   any
	codes  codes
	status int // envelope status; -1: no envelope expected (master gin 404)
	check  func(t *testing.T, r Resp)
}

func onDemandStream(name string, chans ...string) map[string]any {
	ch := map[string]any{}
	for _, c := range chans {
		ch[c] = map[string]any{"url": deadURL, "on_demand": true}
	}
	return map[string]any{"name": name, "channels": ch}
}

// item03: every management API row — method, path, body, HTTP code and
// {status, payload} — with Table 1 differences.
func item03API(t *testing.T) {
	t.Parallel()
	s, _ := liveServer(t)
	ok := codes{200}
	missing := expectCodes("missing_stream")
	exists := expectCodes("already_exists")
	bad := expectCodes("bad_json")
	delAlt := expectCodes("delete_post_or_delete")
	delAltStatus := pick(-1, 1)
	// A management POST without Content-Type: application/json is 415 in
	// refactor (plan 1.4.1, CSRF protection); master has no POST delete.
	noCType := expectCodes("post_without_json_ctype")
	noCTypeStatus := pick(-1, 0)

	payloadSuccess := func(t *testing.T, r Resp) {
		if _, p, _ := r.Envelope(); p != "success" {
			t.Errorf("payload %v, want \"success\"", p)
		}
	}
	errString := func(t *testing.T, r Resp) {
		if _, p, _ := r.Envelope(); func() bool { s, ok := p.(string); return !ok || s == "" }() {
			t.Errorf("error payload is not a message: %s", r.Body)
		}
	}
	multi := func(want map[string]int) func(t *testing.T, r Resp) {
		return func(t *testing.T, r Resp) {
			_, p, _ := r.Envelope()
			m, _ := p.(map[string]any)
			for id, st := range want {
				e, _ := m[id].(map[string]any)
				if e == nil || e["status"] != float64(st) {
					t.Errorf("multi payload[%s] = %v, want status %d", id, m[id], st)
				}
			}
		}
	}

	rows := []apiRow{
		{"streams_list", "GET", "/streams", nil, ok, 1, func(t *testing.T, r Resp) {
			_, p, _ := r.Envelope()
			if m, _ := p.(map[string]any); m["live"] == nil {
				t.Errorf("stream live missing: %s", r.Body)
			}
		}},
		{"stream_add", "POST", "/stream/a/add", onDemandStream("a", "0"), ok, 1, payloadSuccess},
		{"stream_add_exists", "POST", "/stream/a/add", onDemandStream("a", "0"), exists, 0, errString},
		{"stream_add_bad_json", "POST", "/stream/b/add", "{bad", bad, 0, nil},
		{"stream_info", "GET", "/stream/a/info", nil, ok, 1, func(t *testing.T, r Resp) {
			_, p, _ := r.Envelope()
			m, _ := p.(map[string]any)
			if m["name"] != "a" || m["channels"] == nil {
				t.Errorf("info payload %s", r.Body)
			}
		}},
		{"stream_info_missing", "GET", "/stream/zz/info", nil, missing, 0, errString},
		{"stream_edit", "POST", "/stream/a/edit", onDemandStream("a2", "0", "1"), ok, 1, payloadSuccess},
		{"stream_edit_missing", "POST", "/stream/zz/edit", onDemandStream("z", "0"), missing, 0, errString},
		{"stream_edit_bad_json", "POST", "/stream/a/edit", "{bad", bad, 0, nil},
		{"stream_reload", "GET", "/stream/a/reload", nil, ok, 1, payloadSuccess},
		{"stream_reload_missing", "GET", "/stream/zz/reload", nil, missing, 0, errString},
		{"channel_add", "POST", "/stream/a/channel/2/add", map[string]any{"url": deadURL, "on_demand": true}, ok, 1, payloadSuccess},
		{"channel_add_exists", "POST", "/stream/a/channel/2/add", map[string]any{"url": deadURL, "on_demand": true}, exists, 0, errString},
		{"channel_add_missing_stream", "POST", "/stream/zz/channel/0/add", map[string]any{"url": deadURL}, missing, 0, errString},
		{"channel_add_bad_json", "POST", "/stream/a/channel/3/add", "{bad", bad, 0, nil},
		{"channel_edit", "POST", "/stream/a/channel/2/edit", map[string]any{"name": "two", "url": deadURL, "on_demand": true}, ok, 1, payloadSuccess},
		{"channel_edit_missing", "POST", "/stream/a/channel/9/edit", map[string]any{"url": deadURL}, missing, 0, errString},
		{"channel_edit_bad_json", "POST", "/stream/a/channel/2/edit", "{bad", bad, 0, nil},
		{"channel_info", "GET", "/stream/a/channel/2/info", nil, ok, 1, func(t *testing.T, r Resp) {
			_, p, _ := r.Envelope()
			m, _ := p.(map[string]any)
			if m["name"] != "two" || m["url"] != deadURL {
				t.Errorf("channel info %s", r.Body)
			}
			for _, f := range infoNewFields {
				if f == "last_error" {
					continue // only while there is an error; see channel_info_last_error
				}
				if _, ok := m[f]; !ok {
					t.Errorf("channel info lacks new field %q (Table 5): %s", f, r.Body)
				}
			}
		}},
		{"channel_info_missing", "GET", "/stream/a/channel/9/info", nil, missing, 0, errString},
		{"channel_reload", "GET", "/stream/a/channel/2/reload", nil, ok, 1, payloadSuccess},
		{"channel_reload_missing", "GET", "/stream/a/channel/9/reload", nil, missing, 0, errString},
		{"channel_codec_live", "GET", "/stream/live/channel/0/codec", nil, ok, 1, func(t *testing.T, r Resp) {
			_, p, _ := r.Envelope()
			if l, _ := p.([]any); len(l) == 0 {
				t.Errorf("codec payload empty: %s", r.Body)
			}
		}},
		{"channel_codec_missing", "GET", "/stream/zz/channel/0/codec", nil, missing, 0, errString},
		{"channel_codec_not_ready", "GET", "/stream/a/channel/2/codec", nil, expectCodes("codec_not_ready"), 0, func(t *testing.T, r Resp) {
			if r.Dur < 4*time.Second {
				t.Errorf("codec answered after %v, want a ~5 s wait (1.4.1)", r.Dur)
			}
		}},
		{"channel_delete", "GET", "/stream/a/channel/2/delete", nil, ok, 1, payloadSuccess},
		{"channel_delete_again", "GET", "/stream/a/channel/2/delete", nil, missing, 0, errString},
		{"channel_delete_post_no_ctype", "POST", "/stream/a/channel/1/delete", nil, noCType, noCTypeStatus, nil},
		{"channel_delete_post", "POST", "/stream/a/channel/1/delete", "", delAlt, delAltStatus, nil},
		{"channel_delete_method_delete", "DELETE", "/stream/a/channel/0/delete", nil, delAlt, delAltStatus, nil},
		{"multi_add", "POST", "/streams/multi/control/add", map[string]any{"streams": map[string]any{"m1": onDemandStream("m1", "0"), "m2": onDemandStream("m2", "0")}}, ok, 1, multi(map[string]int{"m1": 1, "m2": 1})},
		{"multi_add_partial", "POST", "/streams/multi/control/add", map[string]any{"streams": map[string]any{"m1": onDemandStream("m1", "0"), "m3": onDemandStream("m3", "0")}}, ok, 0, multi(map[string]int{"m1": 0, "m3": 1})},
		{"multi_add_empty", "POST", "/streams/multi/control/add", map[string]any{"streams": map[string]any{}}, codes{400}, 0, nil},
		{"multi_add_bad_json", "POST", "/streams/multi/control/add", "{bad", codes{400}, 0, nil},
		{"multi_delete_partial", "POST", "/streams/multi/control/delete", []string{"m1", "nope"}, ok, 0, multi(map[string]int{"m1": 1, "nope": 0})},
		{"multi_delete_empty", "POST", "/streams/multi/control/delete", []string{}, codes{400}, 0, nil},
		{"stream_delete", "GET", "/stream/a/delete", nil, ok, 1, payloadSuccess},
		{"stream_delete_again", "GET", "/stream/a/delete", nil, missing, 0, errString},
		{"stream_delete_post_no_ctype", "POST", "/stream/m2/delete", nil, noCType, noCTypeStatus, nil},
		{"stream_delete_post", "POST", "/stream/m2/delete", "", delAlt, delAltStatus, nil},
		{"stream_delete_method_delete", "DELETE", "/stream/m3/delete", nil, delAlt, delAltStatus, nil},
	}
	for _, row := range rows {
		ok := t.Run(row.name, func(t *testing.T) {
			r := s.API(row.method, row.path, row.body)
			if !row.codes.has(r.Code) {
				t.Fatalf("%s %s: HTTP %d, want %v (Table 1); body %s", row.method, row.path, r.Code, row.codes, r.Body)
			}
			if row.status >= 0 {
				st, _, isEnv := r.Envelope()
				if !isEnv {
					t.Fatalf("body is not {status, payload}: %s", r.Body)
				}
				if st != row.status {
					t.Errorf("status %d, want %d: %s", st, row.status, r.Body)
				}
				wantCT := "application/json"
				if strings.HasSuffix(row.name, "_bad_json") {
					wantCT = badJSONContentType
				}
				if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, wantCT) {
					t.Errorf("Content-Type %q, want %s", ct, wantCT)
				}
			}
			if row.status == 0 && r.Code >= 400 {
				checkErrorEnvelope(t, row.method+" "+row.path, r.Code, r.Header.Get("Content-Type"), r.Body)
			}
			if row.check != nil {
				row.check(t, r)
			}
		})
		_ = ok
	}

	// last_error (Table 5) is omitted while the channel is fine, so check it
	// on a channel that keeps failing.
	if !isMaster() {
		t.Run("channel_info_last_error", func(t *testing.T) {
			if r := s.API("POST", "/stream/e/add", map[string]any{"name": "e", "channels": map[string]any{"0": map[string]any{"url": deadURL, "on_demand": false}}}); r.Code != 200 {
				t.Fatalf("add: %d %s", r.Code, r.Body)
			}
			var last Resp
			if !eventually(15*time.Second, func() bool {
				last = s.API("GET", "/stream/e/channel/0/info", nil)
				_, p, _ := last.Envelope()
				m, _ := p.(map[string]any)
				e, _ := m["last_error"].(string)
				return e != ""
			}) {
				t.Errorf("channel with a dead source has no last_error after 15 s (Table 5): %s", last.Body)
			}
		})
	}

	// the deleted streams must be gone after POST/DELETE delete in refactor
	if !isMaster() {
		r := s.API("GET", "/streams", nil)
		for _, id := range []string{"m2", "m3"} {
			if strings.Contains(string(r.Body), `"`+id+`"`) {
				t.Errorf("stream %s still listed after POST/DELETE delete", id)
			}
		}
	}

	t.Run("video_paths_missing_stream", func(t *testing.T) {
		want := expectCodes("video_missing_stream")
		for _, p := range []string{
			"/stream/zz/channel/0/hls/live/index.m3u8",
			"/stream/zz/channel/0/hls/live/segment/1/file.ts",
			"/stream/zz/channel/0/hlsll/live/index.m3u8",
			"/stream/zz/channel/0/hlsll/live/init.mp4",
			"/stream/zz/channel/0/hlsll/live/segment/1/x.m4s",
			"/stream/zz/channel/0/hlsll/live/fragment/1/1/x.m4s",
		} {
			r := s.Do("GET", p, nil)
			if !want.has(r.Code) {
				t.Errorf("GET %s: %d, want %v: %s", p, r.Code, want, r.Body)
			}
			checkErrorEnvelope(t, "GET "+p, r.Code, r.Header.Get("Content-Type"), r.Body)
		}
		r := s.Do("POST", "/stream/zz/channel/0/webrtc", nil)
		if !want.has(r.Code) {
			t.Errorf("POST webrtc missing stream: %d, want %v", r.Code, want)
		}
		checkErrorEnvelope(t, "POST webrtc missing stream", r.Code, r.Header.Get("Content-Type"), r.Body)
		sm := expectCodes("save_missing_stream")
		r = s.Do("GET", "/stream/zz/channel/0/save/mp4/fragment/5s", nil)
		if !sm.has(r.Code) {
			t.Errorf("save missing stream: %d, want %v", r.Code, sm)
		}
		if isMaster() && len(r.Body) != 0 {
			t.Errorf("master save on missing stream answers %q, want empty", r.Body)
		}
		checkErrorEnvelope(t, "save missing stream", r.Code, r.Header.Get("Content-Type"), r.Body)
	})
}

// item04: CORS headers and OPTIONS → 204, also in front of Basic Auth.
func item04CORS(t *testing.T) {
	t.Parallel()
	cfg := newConfig(t)
	cfg.Server()["http_login"] = "u"
	cfg.Server()["http_password"] = "p"
	s := startServer(t, cfg)
	for _, p := range []string{"/streams", "/stream/x/add", "/stream/x/channel/0/webrtc", "/stream/x/channel/0/hls/live/index.m3u8"} {
		r := s.Do("OPTIONS", p, nil, "Origin", "http://example.org", "Access-Control-Request-Method", "POST")
		if r.Code != 204 {
			t.Errorf("OPTIONS %s: %d, want 204", p, r.Code)
		}
		if got := r.Header.Get("Access-Control-Allow-Origin"); got != "*" {
			t.Errorf("OPTIONS %s: Allow-Origin %q", p, got)
		}
		m := r.Header.Get("Access-Control-Allow-Methods")
		for _, x := range []string{"GET", "POST", "OPTIONS", "DELETE"} {
			if !strings.Contains(m, x) {
				t.Errorf("OPTIONS %s: Allow-Methods %q lacks %s", p, m, x)
			}
		}
		h := strings.ToLower(r.Header.Get("Access-Control-Allow-Headers"))
		for _, x := range []string{"authorization", "content-type"} {
			if !strings.Contains(h, x) {
				t.Errorf("OPTIONS %s: Allow-Headers %q lacks %s", p, h, x)
			}
		}
	}
	r := s.API("GET", "/streams", nil)
	if r.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Errorf("GET /streams lacks Allow-Origin *")
	}
}

var staticRe = regexp.MustCompile(`(?:href|src)=["'](/static/[^"'?#]+)`)

// item05: Basic Auth closes the management API when login and password are
// set; http_auth closes the UI; /static stays open; video stays public.
func item05BasicAuth(t *testing.T) {
	t.Parallel()
	mgmt := []struct{ m, p string }{
		{"GET", "/streams"}, {"POST", "/stream/x/add"}, {"POST", "/stream/x/edit"}, {"GET", "/stream/x/delete"},
		{"GET", "/stream/x/reload"}, {"GET", "/stream/x/info"}, {"POST", "/streams/multi/control/add"},
		{"POST", "/streams/multi/control/delete"}, {"POST", "/stream/x/channel/0/add"}, {"POST", "/stream/x/channel/0/edit"},
		{"GET", "/stream/x/channel/0/delete"}, {"GET", "/stream/x/channel/0/codec"}, {"GET", "/stream/x/channel/0/reload"},
		{"GET", "/stream/x/channel/0/info"},
	}
	for _, httpAuth := range []bool{false, true} {
		name := map[bool]string{false: "http_auth_false", true: "http_auth_true"}[httpAuth]
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := newConfig(t)
			cfg.Server()["http_login"] = "user"
			cfg.Server()["http_password"] = "pass"
			cfg.Server()["http_auth"] = httpAuth
			s := startServer(t, cfg)
			for _, e := range mgmt {
				r := s.Do(e.m, e.p, "{}")
				if r.Code != 401 {
					t.Errorf("%s %s without auth: %d, want 401", e.m, e.p, r.Code)
				}
				if !strings.HasPrefix(r.Header.Get("WWW-Authenticate"), "Basic") {
					t.Errorf("%s %s: no WWW-Authenticate Basic", e.m, e.p)
				}
			}
			if r := s.Do("GET", "/streams", nil, "Authorization", basicAuth("user", "wrong")); r.Code != 401 {
				t.Errorf("wrong password: %d", r.Code)
			}
			if r := s.Do("GET", "/streams", nil, "Authorization", basicAuth("user", "pass")); r.Code != 200 {
				t.Errorf("right password: %d", r.Code)
			}
			// UI
			if noUI {
				t.Log("PARITY_NO_UI=1: UI part skipped (stage 6 not merged)")
			} else {
				checkUIAuth(t, s, httpAuth)
			}
			// video stays public: not 401 on a missing stream
			if r := s.Do("GET", "/stream/zz/channel/0/hls/live/index.m3u8", nil); r.Code == 401 {
				t.Errorf("HLS behind Basic Auth")
			}
			v := url.Values{"data": {"x"}}
			if r := s.Do("POST", "/stream/zz/channel/0/webrtc", []byte(v.Encode())); r.Code == 401 {
				t.Errorf("WebRTC behind Basic Auth")
			}
		})
	}
	t.Run("login_without_password_leaves_api_open", func(t *testing.T) {
		t.Parallel()
		cfg := newConfig(t)
		cfg.Server()["http_login"] = "user"
		s := startServer(t, cfg)
		if r := s.Do("GET", "/streams", nil); r.Code != 200 {
			t.Errorf("GET /streams: %d, want 200", r.Code)
		}
	})
}

// issue423: codec, WebRTC and HLS-LL init answer 503 (refactor) while the
// source has no codecs; master answers 500 after the ~5 s wait.
func issue423Codec(t *testing.T) {
	t.Parallel()
	cfg := newConfig(t)
	cfg.AddStream("dead", "dead", map[string]map[string]any{"0": {"url": deadURL, "on_demand": false}})
	s := startServer(t, cfg)
	want := expectCodes("codec_not_ready")
	r := s.API("GET", "/stream/dead/channel/0/codec", nil)
	if !want.has(r.Code) {
		t.Errorf("codec: %d, want %v: %s", r.Code, want, r.Body)
	}
	if st, _, ok := r.Envelope(); !ok || st != 0 {
		t.Errorf("codec body: %s", r.Body)
	}
	checkErrorEnvelope(t, "codec", r.Code, r.Header.Get("Content-Type"), r.Body)
	v := url.Values{"data": {"eA=="}}
	r = s.Do("POST", "/stream/dead/channel/0/webrtc", []byte(v.Encode()), "Content-Type", "application/x-www-form-urlencoded")
	if !want.has(r.Code) {
		t.Errorf("webrtc: %d, want %v: %s", r.Code, want, r.Body)
	}
	checkErrorEnvelope(t, "webrtc", r.Code, r.Header.Get("Content-Type"), r.Body)
	r = s.Do("GET", "/stream/dead/channel/0/hlsll/live/init.mp4", nil)
	if !want.has(r.Code) {
		t.Errorf("hlsll init: %d, want %v: %s", r.Code, want, r.Body)
	}
	checkErrorEnvelope(t, "hlsll init", r.Code, r.Header.Get("Content-Type"), r.Body)
}

// checkUIAuth checks the UI part of item 5: http_auth closes the pages,
// /static stays open.
func checkUIAuth(t *testing.T, s *Server, httpAuth bool) {
	t.Helper()
	ui := s.Do("GET", "/", nil)
	wantUI := pick(200, 200)
	if httpAuth {
		wantUI = 401
	}
	if ui.Code != wantUI {
		t.Errorf("GET / without auth: %d, want %d", ui.Code, wantUI)
	}
	page := s.Do("GET", "/", nil, "Authorization", basicAuth("user", "pass"))
	if page.Code != 200 {
		t.Fatalf("GET / with auth: %d", page.Code)
	}
	m := staticRe.FindAllStringSubmatch(string(page.Body), -1)
	if len(m) == 0 {
		t.Fatalf("no /static/ asset referenced from /")
	}
	for _, x := range m[:min(3, len(m))] {
		if r := s.Do("GET", x[1], nil); r.Code != 200 {
			t.Errorf("GET %s without auth: %d, want 200", x[1], r.Code)
		}
	}
}
