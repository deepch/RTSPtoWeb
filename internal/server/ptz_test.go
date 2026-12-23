package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/deepch/RTSPtoWeb/internal/onvif/onviftest"
)

func TestPTZ(t *testing.T) {
	c := onviftest.New(t)
	e := newEnv(t, `{"server":{"http_login":"u","http_password":"p"},"streams":{"a":{"channels":{"0":{"url":"rtsp://localhost/live","on_demand":true,"onvif":{"host":"`+c.Host()+`"}}}}}}`)
	path := "/stream/a/channel/0/ptz"
	if r := e.do("POST", path, "{}"); r.code != 401 {
		t.Fatal(r.code)
	}
	if r := e.do("POST", path, "{}", "Authorization", "Basic dTpw"); r.code != 403 {
		t.Fatal(r.code)
	}
	if r := e.do("POST", path, `{"action":"left","profile":"main"}`, "Authorization", "Basic dTpw", "X-PTZ", "1", "Sec-Fetch-Site", "cross-site"); r.code != 403 {
		t.Fatal(r.code)
	}
	for _, a := range []string{"profiles", "presets", "left", "in", "stop", "goto"} {
		r := e.do("POST", path, `{"action":"`+a+`","profile":"main","preset":"1"}`, "Authorization", "Basic dTpw", "X-PTZ", "1")
		if r.code != 200 {
			t.Fatal(a, r.code, r.body)
		}
	}
	if c.Count("Stop") != 1 || c.Count("ContinuousMove") != 2 || c.Count("GotoPreset") != 1 || !strings.Contains(c.Bodies(), "PT1S") {
		t.Fatal("missing camera command")
	}
}

func TestPTZGotoPreset(t *testing.T) {
	for _, tc := range []struct {
		name, preset       string
		code, reads, moves int
	}{
		{"known", "1", http.StatusOK, 1, 1},
		{"unknown", "missing", http.StatusBadGateway, 1, 0},
		{"empty", "", http.StatusBadRequest, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := onviftest.New(t)
			e := newEnv(t, onvifConfig(c.Host(), `"http_login":"u","http_password":"p"`))
			got := e.do("POST", "/stream/cam/channel/0/ptz", `{"action":"goto","profile":"main","preset":"`+tc.preset+`"}`, "Authorization", "Basic dTpw", "X-PTZ", "1")
			if got.code != tc.code {
				t.Fatalf("HTTP %d, want %d", got.code, tc.code)
			}
			if got.code == http.StatusOK {
				st, p := envelope(t, got)
				choices, ok := p.(map[string]any)
				if st != 1 || !ok || len(choices) != 1 || choices["1"] != "Home" {
					t.Fatal("missing preset map")
				}
			} else if got.body != "" {
				t.Fatal("PTZ error should have an empty body")
			}
			if c.Count("GetPresets") != tc.reads || c.Count("GotoPreset") != tc.moves || c.Count("ContinuousMove") != 0 {
				t.Fatalf("GetPresets=%d GotoPreset=%d ContinuousMove=%d", c.Count("GetPresets"), c.Count("GotoPreset"), c.Count("ContinuousMove"))
			}
		})
	}
}
