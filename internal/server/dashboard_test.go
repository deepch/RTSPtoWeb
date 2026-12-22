package server

import (
	"strings"
	"testing"
)

func TestDashboardIdle(t *testing.T) {
	e := newEnv(t, `{"server":{"http_login":"u","http_password":"p"},"streams":{"a":{"channels":{"0":{"url":"rtsp://secret@localhost/live","on_demand":true}}}}}`)
	if r := e.do("GET", "/dashboard", ""); r.code != 401 {
		t.Fatal(r.code)
	}
	r := e.do("GET", "/dashboard", "", "Authorization", "Basic dTpw")
	if r.code != 200 || strings.Contains(r.body, "secret") || !strings.Contains(r.body, `"idle"`) {
		t.Fatal(r.body)
	}
}

func TestDashboardRequiresConfiguredCredentials(t *testing.T) {
	e := newEnv(t, emptyConfig)
	if r := e.do("GET", "/dashboard", ""); r.code != 403 {
		t.Fatalf("unconfigured dashboard returned %d", r.code)
	}
}
