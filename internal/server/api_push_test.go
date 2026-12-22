package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/push"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

const (
	ytKey     = "abcd-efgh-ijkl-mnop"
	twitchKey = "live_123456_SeCrEt"
	pushCfg   = `{"streams": {"s": {"channels": {"0": {"url": "fake://cam", "push": [
		{"url": "rtmp://a.rtmp.youtube.com/live2/` + ytKey + `"},
		{"url": "rtmp://live.twitch.tv/app/` + twitchKey + `", "audio": "none"}]}}}}}`
)

func TestMaskPushURL(t *testing.T) {
	for in, want := range map[string]string{
		"rtmp://a.rtmp.youtube.com/live2/KEY":    "rtmp://a.rtmp.youtube.com/live2/***",
		"rtmps://h:443/app/KEY?token=t&x=1":      "rtmps://h:443/app/***",
		"rtmp://u:pw@h/app/KEY":                  "rtmp://u:***@h/app/***",
		"rtmp://h/app/":                          "rtmp://h/app/",
		"rtmp://h":                               "rtmp://h",
		"rtmp://h?password=s":                    "rtmp://h?password=***",
		"rtmp://h/app/KEY#frag":                  "rtmp://h/app/***",
		"rtmp://h/app/stream?k=a/b":              "rtmp://h/app/***",
		"rtmp://u:p/w@h/app/KEY":                 "rtmp://u:***@h/app/***",
		"rtmp://live.twitch.tv/app/" + twitchKey: "rtmp://live.twitch.tv/app/***",
	} {
		if got := maskPushURL(in); got != want {
			t.Errorf("maskPushURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestKeepPushURL(t *testing.T) {
	yt1, yt2, tw := "rtmp://a.rtmp.youtube.com/live2/K1", "rtmp://a.rtmp.youtube.com/live2/K2", "rtmp://live.twitch.tv/app/K3"
	stored := []string{yt1, tw, yt2}
	for _, tc := range []struct {
		in   string
		at   int
		want string
	}{
		{"rtmp://live.twitch.tv/app/***", 0, tw},        // found anywhere
		{"rtmp://a.rtmp.youtube.com/live2/***", 0, yt1}, // two alike: the edited one
		{"rtmp://a.rtmp.youtube.com/live2/***", 2, yt2}, // two alike: the edited one
		{"rtmp://a.rtmp.youtube.com/live2/NEW", 0, "rtmp://a.rtmp.youtube.com/live2/NEW"},
		{"rtmp://other/live2/NEW", 0, "rtmp://other/live2/NEW"},
	} {
		got, err := keepPushURL(tc.in, stored, tc.at)
		if err != nil || got != tc.want {
			t.Errorf("keepPushURL(%q, %d) = %q, %v, want %q", tc.in, tc.at, got, err, tc.want)
		}
	}
	for _, tc := range []struct {
		in string
		at int
	}{
		{"rtmp://a.rtmp.youtube.com/live2/***", 1}, // two alike, neither edited
		{"rtmp://evil/live2/***", 0},               // the key would go elsewhere
		{"rtmp://a.rtmp.youtube.com/other/***", 0}, // another app
		{"rtmps://a.rtmp.youtube.com/live2/***", 0},
		{"rtmp://u:***@a.rtmp.youtube.com/live2/K9", 0},
	} {
		if got, err := keepPushURL(tc.in, stored, tc.at); !errors.Is(err, errKeyRequired) {
			t.Errorf("keepPushURL(%q, %d) = %q, %v, want errKeyRequired", tc.in, tc.at, got, err)
		}
	}
	if _, err := keepPushURL("rtmp://h/app/***", nil, -1); !errors.Is(err, errKeyRequired) {
		t.Errorf("*** with nothing stored: %v", err)
	}
}

// The stream key is masked in every answer and kept when the masked URL
// comes back; a new key replaces it, a masked key for another address is
// refused.
func TestPushAPI(t *testing.T) {
	e := newEnv(t, pushCfg)
	targets := func() []config.Push { return e.reg.Streams()["s"].Channels["0"].Push }
	noKey := func(what string, r response) {
		t.Helper()
		if strings.Contains(r.body, ytKey) || strings.Contains(r.body, twitchKey) || strings.Contains(r.body, "NEWKEY") {
			t.Errorf("%s: stream key in the answer: %s", what, r.body)
		}
	}
	for _, p := range []string{"/streams", "/stream/s/info", "/stream/s/channel/0/info", "/stream/s/channel/0/push"} {
		got := e.do("GET", p, "")
		if got.code != http.StatusOK {
			t.Fatalf("%s: %d %s", p, got.code, got.body)
		}
		noKey(p, got)
		if !strings.Contains(got.body, "rtmp://a.rtmp.youtube.com/live2/***") {
			t.Errorf("%s: no masked target: %s", p, got.body)
		}
	}

	// list
	got := e.do("GET", "/stream/s/channel/0/push", "")
	var list struct {
		Payload []struct {
			Index  int         `json:"index"`
			URL    string      `json:"url"`
			Audio  string      `json:"audio"`
			Status push.Status `json:"status"`
		} `json:"payload"`
	}
	if err := json.Unmarshal([]byte(got.body), &list); err != nil || len(list.Payload) != 2 {
		t.Fatalf("list: %v %s", err, got.body)
	}
	if p := list.Payload[1]; p.Index != 1 || p.URL != "rtmp://live.twitch.tv/app/***" || p.Audio != "none" || p.Status.State != push.StateConnecting {
		t.Errorf("list[1] = %+v", p)
	}
	if list.Payload[0].Audio != "auto" {
		t.Errorf("list[0] audio %q", list.Payload[0].Audio)
	}

	ok := func(method, path, body string) {
		t.Helper()
		got := e.do(method, path, body)
		noKey(path, got)
		if got.code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, got.code, got.body)
		}
	}
	refused := func(method, path, body string, code int, text string) {
		t.Helper()
		before := targets()
		got := e.do(method, path, body)
		noKey(path, got)
		if _, p := envelope(t, got); got.code != code || !strings.Contains(p.(string), text) {
			t.Errorf("%s %s %s: %d %s, want %d %q", method, path, body, got.code, got.body, code, text)
		}
		if after := targets(); len(after) != len(before) || (len(after) > 0 && after[0] != before[0]) {
			t.Errorf("refused change changed the targets: %+v", after)
		}
	}

	// edit with the masked URL: key kept, audio changed, saved with the key
	ok("POST", "/stream/s/channel/0/push/0/edit", `{"url": "rtmp://a.rtmp.youtube.com/live2/***", "audio": "silent"}`)
	if p := targets()[0]; p.URL != "rtmp://a.rtmp.youtube.com/live2/"+ytKey || p.Audio != "silent" {
		t.Errorf("edit: %+v", p)
	}
	if saved := e.savedStreams()["s"].Channels["0"].Push[0]; saved.URL != "rtmp://a.rtmp.youtube.com/live2/"+ytKey || saved.Audio != "silent" {
		t.Errorf("saved %+v", saved)
	}
	// a new key replaces
	ok("POST", "/stream/s/channel/0/push/1/edit", `{"url": "rtmp://live.twitch.tv/app/NEWKEY"}`)
	if p := targets()[1]; p.URL != "rtmp://live.twitch.tv/app/NEWKEY" || p.Audio != "" {
		t.Errorf("new key: %+v", p)
	}
	// the stored key does not go to another address
	refused("POST", "/stream/s/channel/0/push/0/edit", `{"url": "rtmp://evil.example/live2/***"}`, http.StatusBadRequest, "stream key required")
	refused("POST", "/stream/s/channel/0/push/add", `{"url": "rtmp://a.rtmp.youtube.com/live2/***"}`, http.StatusBadRequest, "stream key required")
	// checked as config.Normalize does
	refused("POST", "/stream/s/channel/0/push/add", `{"url": "http://h/app/secretish"}`, http.StatusBadRequest, "not an rtmp://")
	refused("POST", "/stream/s/channel/0/push/add", `{"url": "rtmp://h/app/k", "audio": "loud"}`, http.StatusBadRequest, "audio")
	refused("POST", "/stream/s/channel/0/push/7/edit", `{"url": "rtmp://h/app/k"}`, http.StatusNotFound, "push target not found")
	refused("DELETE", "/stream/s/channel/0/push/x/delete", "", http.StatusNotFound, "push target not found")
	refused("GET", "/stream/s/channel/9/push", "", http.StatusNotFound, "stream not found")
	refused("POST", "/stream/s/channel/0/push/add", `{"url": `, http.StatusBadRequest, "")
	if got := e.do("POST", "/stream/s/channel/0/push/add", `{"url": "rtmp://h/app/k"}`, "Content-Type", "text/plain"); got.code != http.StatusUnsupportedMediaType {
		t.Errorf("add without JSON: %d", got.code)
	}

	// add and delete
	ok("POST", "/stream/s/channel/0/push/add", `{"url": "rtmps://live.example:443/app/k3", "audio": "camera"}`)
	if ts := targets(); len(ts) != 3 || ts[2].URL != "rtmps://live.example:443/app/k3" {
		t.Fatalf("add: %+v", ts)
	}
	ok("DELETE", "/stream/s/channel/0/push/2/delete", "")
	ok("POST", "/stream/s/channel/0/push/1/delete", "")
	if ts := targets(); len(ts) != 1 || ts[0].URL != "rtmp://a.rtmp.youtube.com/live2/"+ytKey {
		t.Fatalf("delete: %+v", ts)
	}
	if got := e.do("GET", "/stream/s/channel/0/push/0/delete", ""); got.code == 200 || len(targets()) != 1 {
		t.Fatal("GET must not delete push targets")
	}
	ok("DELETE", "/stream/s/channel/0/push/0/delete", "")
	if ts := targets(); ts != nil {
		t.Fatalf("delete all: %+v", ts)
	}
	if saved := e.savedStreams()["s"].Channels["0"].Push; saved != nil {
		t.Errorf("saved after delete: %+v", saved)
	}
}

// Channel and stream edits keep the targets: a body without "push" keeps
// them, masked URLs sent back keep their keys, even in another order.
func TestPushKeptOnChannelEdit(t *testing.T) {
	e := newEnv(t, pushCfg)
	targets := func() []config.Push { return e.reg.Streams()["s"].Channels["0"].Push }
	want := targets()
	check := func(what string) {
		t.Helper()
		if got := targets(); len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
			t.Errorf("%s: %+v", what, got)
		}
	}
	if got := e.do("POST", "/stream/s/channel/0/edit", `{"url": "fake://cam", "on_demand": true}`); got.code != http.StatusOK {
		t.Fatalf("channel edit: %d %s", got.code, got.body)
	}
	check("channel edit without push")

	// The UI sends back what /info gave it.
	info := e.do("GET", "/stream/s/channel/0/info", "")
	var m struct {
		Payload map[string]any `json:"payload"`
	}
	if err := json.Unmarshal([]byte(info.body), &m); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(m.Payload)
	if got := e.do("POST", "/stream/s/channel/0/edit", string(body)); got.code != http.StatusOK {
		t.Fatalf("channel edit with the info answer: %d %s", got.code, got.body)
	}
	check("channel edit with masked push")

	// stream edit with the targets swapped
	if got := e.do("POST", "/stream/s/edit", `{"channels": {"0": {"url": "fake://cam", "push": [
		{"url": "rtmp://live.twitch.tv/app/***", "audio": "none"}, {"url": "rtmp://a.rtmp.youtube.com/live2/***"}]}}}`); got.code != http.StatusOK {
		t.Fatalf("stream edit: %d %s", got.code, got.body)
	}
	if got := targets(); len(got) != 2 || got[0] != want[1] || got[1] != want[0] {
		t.Errorf("swapped: %+v", got)
	}
	if got := e.do("POST", "/stream/s/edit", `{"channels": {"0": {"url": "fake://cam", "push": [{"url": "rtmp://evil/app/***"}]}}}`); got.code != http.StatusBadRequest {
		t.Errorf("stream edit to another address: %d %s", got.code, got.body)
	}
	// "push": [] removes them
	if got := e.do("POST", "/stream/s/channel/0/edit", `{"url": "fake://cam", "push": []}`); got.code != http.StatusOK || len(targets()) != 0 {
		t.Errorf("push []: %d %+v", got.code, targets())
	}
}

// The push API is behind Basic Auth like the rest of the management API.
func TestPushAuth(t *testing.T) {
	e := newEnv(t, `{"server": {"http_login": "u", "http_password": "p"}, "streams": {"s": {"channels": {"0": {"url": "fake://cam"}}}}}`)
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/stream/s/channel/0/push", ""},
		{"POST", "/stream/s/channel/0/push/add", `{"url": "rtmp://h/app/k"}`},
		{"POST", "/stream/s/channel/0/push/0/edit", `{"url": "rtmp://h/app/k"}`},
		{"DELETE", "/stream/s/channel/0/push/0/delete", ""},
	} {
		if got := e.do(r.method, r.path, r.body); got.code != http.StatusUnauthorized {
			t.Errorf("%s %s: %d", r.method, r.path, got.code)
		}
	}
	if got := e.do("GET", "/stream/s/channel/0/push", "", "Authorization", "Basic dTpw"); got.code != http.StatusOK {
		t.Errorf("with credentials: %d %s", got.code, got.body)
	}
}

// fakeIngest is an RTMP server connection that accepts everything.
type fakeIngest struct {
	mu     sync.Mutex
	closed bool
}

func (f *fakeIngest) WriteHeader([]av.CodecData) error { return nil }
func (f *fakeIngest) WritePacket(av.Packet) error      { return nil }
func (f *fakeIngest) TxBytes() uint64                  { return 0 }
func (f *fakeIngest) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
	return nil
}

// The list shows the state of the running pushers, and a change through
// the API reaches them without a restart of the camera.
func TestPushStatus(t *testing.T) {
	cfg, _, err := config.Parse([]byte(pushCfg))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	dialed := map[string]int{}
	m := push.NewManager(push.Options{Dial: func(_ context.Context, url string) (push.Publisher, error) {
		mu.Lock()
		defer mu.Unlock()
		dialed[url]++
		if strings.Contains(url, "twitch") {
			return nil, errors.New("dial tcp: connection refused " + url)
		}
		return &fakeIngest{}, nil
	}, RetryMin: time.Hour})
	cameras := 0
	dial := fakeDial(t)
	ctx, cancel := context.WithCancel(context.Background())
	reg := streams.New(ctx, streams.Options{Output: m.Run, Relay: relay.Options{
		Dial: func(c relay.Config) (relay.Source, error) {
			mu.Lock()
			cameras++
			mu.Unlock()
			return dial(c)
		},
		RetryDelay: 10 * time.Millisecond, CodecTimeout: time.Second, PacketTimeout: time.Minute,
		Logf: func(string, ...any) {},
	}})
	t.Cleanup(func() { cancel(); reg.Wait() })
	if err := reg.AddStream("s", cfg.Streams["s"]); err != nil {
		t.Fatal(err)
	}
	e := &testEnv{t: t, reg: reg, srv: New(reg, Options{Config: cfg, Push: m})}

	var list struct {
		Payload []struct {
			Status push.Status `json:"status"`
		} `json:"payload"`
	}
	eventually(t, "states", func() bool {
		got := e.do("GET", "/stream/s/channel/0/push", "")
		if strings.Contains(got.body, twitchKey) || strings.Contains(got.body, ytKey) {
			t.Fatalf("key in the answer: %s", got.body)
		}
		if json.Unmarshal([]byte(got.body), &list) != nil || len(list.Payload) != 2 {
			return false
		}
		yt, tw := list.Payload[0].Status, list.Payload[1].Status
		// The fake camera sends no frames: connected, waiting for a key frame.
		return yt.Sessions == 1 && strings.HasPrefix(yt.Video, "H.264") && tw.State == push.StateError &&
			strings.Contains(tw.Error, "connection refused")
	})

	if got := e.do("POST", "/stream/s/channel/0/push/add", `{"url": "rtmp://backup.example/live/k"}`); got.code != http.StatusOK {
		t.Fatalf("add: %d %s", got.code, got.body)
	}
	eventually(t, "the new target dialed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return dialed["rtmp://backup.example/live/k"] == 1
	})
	mu.Lock()
	defer mu.Unlock()
	if cameras != 1 || dialed["rtmp://a.rtmp.youtube.com/live2/"+ytKey] != 1 {
		t.Errorf("a push change restarted the camera (%d dials) or an unchanged target (%v)", cameras, dialed)
	}
}
