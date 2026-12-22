package server

import (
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
