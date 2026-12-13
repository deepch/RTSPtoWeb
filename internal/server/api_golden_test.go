package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

// goldenStep is one request of testdata/master/*.golden.json and the answer
// RTSPtoWeb master ce4559e gave to it (recorded with testdata/master/record.sh
// from the steps*.json next to it).
type goldenStep struct {
	Method      string `json:"method"`
	Path        string `json:"path"`
	Body        string `json:"body"`
	User        string `json:"user"`
	Password    string `json:"password"`
	Code        int    `json:"code"`
	ContentType string `json:"content_type"`
	Response    string `json:"response"`
}

func loadGolden(t *testing.T, name string) []goldenStep {
	t.Helper()
	data, err := os.ReadFile("testdata/master/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var steps []goldenStep
	if err := json.Unmarshal(data, &steps); err != nil {
		t.Fatal(err)
	}
	return steps
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// wantCode is the master code with the changes of plan 1.4 and 1.4.1: a
// missing stream or channel is 404, an existing one 409, codecs that are
// not ready 503. Master answered 500 to all of them.
func wantCode(master int, payload any) int {
	if master != http.StatusInternalServerError {
		return master
	}
	switch payload {
	case "stream not found":
		return http.StatusNotFound
	case "stream already exists", "stream channel already exists":
		return http.StatusConflict
	case "stream channel codec not ready, possible stream offline":
		return http.StatusServiceUnavailable
	}
	return master
}

// wantPayload is the master payload with the changes of plan 1.4: camera
// passwords are masked (owner decision 6).
func wantPayload(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, x := range v {
			if s, ok := x.(string); ok && k == "url" {
				out[k] = maskURL(s)
				continue
			}
			out[k] = wantPayload(x)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, x := range v {
			out[i] = wantPayload(x)
		}
		return out
	}
	return v
}

// dropInfo removes the fields the info routes add (plan 1.4) after
// checking that they are there.
func dropInfo(t *testing.T, path string, v any) {
	t.Helper()
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	check := func(ch map[string]any) {
		for _, k := range []string{"viewers", "bitrate"} {
			if _, ok := ch[k]; !ok {
				t.Errorf("%s: channel has no %q: %v", path, k, ch)
			}
			delete(ch, k)
		}
		delete(ch, "last_error")
	}
	if chans, ok := m["channels"].(map[string]any); ok {
		for _, ch := range chans {
			check(ch.(map[string]any))
		}
		return
	}
	check(m)
}

func decodeJSON(t *testing.T, what, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%s: %v: %q", what, err, s)
	}
	return v
}

// replay sends the recorded steps in order and compares every answer with
// master's: HTTP code, Content-Type and the decoded envelope.
func replay(t *testing.T, e *testEnv, steps []goldenStep) {
	for i, st := range steps {
		name := fmt.Sprintf("%02d %s %s", i, st.Method, st.Path)
		var hdr []string
		if st.User != "" {
			req, _ := http.NewRequest("GET", "/", nil)
			req.SetBasicAuth(st.User, st.Password)
			hdr = []string{"Authorization", req.Header.Get("Authorization")}
		}
		got := e.do(st.Method, st.Path, st.Body, hdr...)

		if st.Response == "" {
			// OPTIONS 204, and the 401 of gin.BasicAuth without a body;
			// the 401 now carries the envelope.
			if got.code != st.Code {
				t.Errorf("%s: code %d, master %d (%s)", name, got.code, st.Code, got.body)
			}
			if st.Code == http.StatusUnauthorized {
				envelope(t, got)
				if h := got.header.Get("WWW-Authenticate"); h != `Basic realm="Authorization Required"` {
					t.Errorf("%s: WWW-Authenticate %q", name, h)
				}
			}
			continue
		}
		master := decodeJSON(t, name+" master", st.Response).(map[string]any)
		if code := wantCode(st.Code, master["payload"]); got.code != code {
			t.Errorf("%s: code %d, want %d (master %d): %s", name, got.code, code, st.Code, got.body)
		}
		// Master answered broken JSON with text/plain; every answer is
		// JSON now (plan 1.4.1).
		if ct := got.header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Errorf("%s: Content-Type %q, master %q", name, ct, st.ContentType)
		}
		if strings.Contains(got.body, `\u0026`) || strings.Contains(got.body, `\u003c`) {
			t.Errorf("%s: & or < is escaped (#367, #473): %s", name, got.body)
		}
		if !strings.HasPrefix(got.body, "{\n    \"status\": ") {
			t.Errorf("%s: not indented as gin IndentedJSON: %s", name, got.body)
		}
		ours := decodeJSON(t, name, got.body).(map[string]any)
		if strings.HasSuffix(st.Path, "/info") && ours["status"] == 1.0 {
			dropInfo(t, name, ours["payload"])
		}
		want := wantPayload(master)
		if st.Path == "/streams" && master["payload"] == nil {
			// sheriff gave null for no streams; an empty object is
			// what clients iterate over.
			want.(map[string]any)["payload"] = map[string]any{}
		}
		if !reflect.DeepEqual(ours, want) {
			t.Errorf("%s:\n got %v\nwant %v", name, ours, want)
		}
	}
}

// TestGoldenAPI replays every management route of master against the new
// server and expects master's answers, except for the changes of plan 1.4
// and 1.4.1 (codes, masked passwords, info fields, no HTML escaping).
func TestGoldenAPI(t *testing.T) {
	e := newEnv(t, readFile(t, "testdata/master/config.json"))
	replay(t, e, loadGolden(t, "api.golden.json"))
}

// TestGoldenBasicAuth replays the Basic Auth recordings of master.
func TestGoldenBasicAuth(t *testing.T) {
	e := newEnv(t, readFile(t, "testdata/master/config-auth.json"))
	replay(t, e, loadGolden(t, "auth.golden.json"))
}
