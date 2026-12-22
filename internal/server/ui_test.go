package server

import (
	"strings"
	"testing"
)

func TestUI(t *testing.T) {
	e := newEnv(t, `{"server":{"http_demo":true},"streams":{"live":{"name":"<Lobby>","channels":{"3":{"url":"rtsp://user:secret@camera/live","on_demand":true}}}}}`)
	for _, path := range []string{"/", "/ui/stream/list", "/ui/stream/edit/live", "/ui/player/all/live/3", "/ui/multiview"} {
		got := e.do("GET", path, "")
		if got.code != 200 || strings.Contains(got.body, "secret") || strings.Contains(got.body, "<Lobby>") {
			t.Errorf("%s: %d or unsafe markup", path, got.code)
		}
	}
	if got := e.do("GET", "/pages/player/mse/live/3?embed=1", ""); got.code != 301 || got.header.Get("Location") != "/ui/player/mse/live/3?embed=1" {
		t.Errorf("redirect: %+v", got)
	}
	if got := e.do("POST", "/pages/multiview/full", `{"grid":4,"player":{"0":{"uuid":"live","channel":3,"playerType":"mse"}}}`); got.code != 200 || !strings.Contains(got.body, `data-channel="3"`) {
		t.Errorf("preset: %d", got.code)
	}
}

func TestUIAccess(t *testing.T) {
	off := newEnv(t, emptyConfig)
	auth := newEnv(t, `{"server":{"http_demo":true,"http_auth":true,"http_login":"user","http_password":"pass"}}`)
	for _, path := range []string{"/", "/ui/stream/add", "/pages/stream/add", "/static/js/app.js"} {
		if got := off.do("GET", path, ""); got.code != 404 {
			t.Errorf("disabled %s: %d", path, got.code)
		}
		want := 401
		if strings.HasPrefix(path, "/static/") {
			want = 200
		}
		if got := auth.do("GET", path, ""); got.code != want {
			t.Errorf("auth %s: %d", path, got.code)
		}
	}
}

func TestCameraPages(t *testing.T) {
	e := newEnv(t, `{"server":{"http_demo":true},"streams":{"cam":{"name":"Lobby","channels":{"0":{"url":"rtsp://camera/live","on_demand":true}}}}}`)
	for path, want := range map[string]string{
		"/": "data-replace", "/ui/stream/list": "Manage Lobby", "/ui/stream/add": "rtmp://host/app/stream", "/ui/multiview": "1 column",
		"/ui/player/all/cam/0": "LL-HLS", "/ui/player/mse/cam/0": "data-badge-text",
	} {
		got := e.do("GET", path, "")
		if got.code != 200 || !strings.Contains(got.body, want) || strings.Contains(got.body, ">Home</a>") {
			t.Errorf("%s: HTTP %d, expected %q and camera navigation", path, got.code, want)
		}
	}
}

func TestLowLatencyPlayer(t *testing.T) {
	e := newEnv(t, `{"server":{"http_demo":true},"streams":{"cam":{"channels":{"0":{"url":"rtsp://camera/live","on_demand":true}}}}}`)
	const path = "/ui/player/hlsll/cam/0"
	for _, entry := range []string{"/ui/stream/list", "/ui/player/hls/cam/0", path} {
		got := e.do("GET", entry, "")
		if got.code != 200 || !strings.Contains(got.body, `href="`+path+`"`) {
			t.Errorf("missing LL-HLS link on %s", entry)
		}
		if entry == path && !strings.Contains(got.body, `data-kind="hlsll"`) {
			t.Error("wrong playback mode")
		}
	}
}
