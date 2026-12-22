package server

import (
	"os"
	"strings"
	"testing"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

func TestSettingsAccessAndPersistence(t *testing.T) {
	const path = "/server/settings"
	const input = `{"server":{"http_login":"u","http_password":"p","ice_credential":"private","extension":"keep"},"streams":{},"channel_defaults":{"retry_seconds":4},"plugin":"extra"}`
	e := newEnv(t, input)
	auth := []string{"Authorization", basicUP}
	headers := []string{"Authorization", basicUP, "Origin", "http://example.com", "X-RTSPtoWeb-Settings", "1"}
	const body = `{"log_level":"warn","save_max_duration":"45m","webrtc_port":5800}`
	if r := newEnv(t, "{}").do("POST", path, body, headers...); r.code != 403 {
		t.Fatalf("open server: %+v", r)
	}
	for _, test := range []struct {
		code    int
		headers []string
	}{
		{401, nil}, {403, auth}, {403, headers[:4]}, {403, append(headers[:2:2], "Origin", "https://evil.example", "X-RTSPtoWeb-Settings", "1")}, {403, append(headers, "Sec-Fetch-Site", "cross-site")},
	} {
		if r := e.do("POST", path, body, test.headers...); r.code != test.code {
			t.Fatalf("want %d: %+v", test.code, r)
		}
	}
	for _, bad := range []string{`{"http_password":""}`, `{"http_port":":80"}`, `{"log_level":null}`, `{"Log_Level":"warn"}`, `{"webrtc_port_min":3}`, `{"webrtc_port":65536}`, `{"save_max_total":-1}`, `{"save_max_duration":"invalid"}`, `{"log_level":"bad"}`, body + body} {
		if r := e.do("POST", path, bad, headers...); r.code != 400 {
			t.Fatalf("%s: %+v", bad, r)
		}
	}
	if data, _ := os.ReadFile(e.path); string(data) != input {
		t.Fatal("failed request modified the file")
	}
	for _, r := range []response{e.do("POST", path, body, headers...), e.do("GET", path, "", auth...)} {
		if r.code != 200 || strings.Contains(r.body, "private") || strings.Contains(r.body, "http_password") || !strings.Contains(r.body, `"restart": true`) {
			t.Fatalf("settings: %+v", r)
		}
	}
	if e.srv.opts.Config.Server.LogLevel != "" {
		t.Fatal("changed running settings")
	}
	data, _ := os.ReadFile(e.path)
	if !strings.Contains(string(data), "keep") || !strings.Contains(string(data), "extra") {
		t.Fatal("lost extensions")
	}
	if r := e.do("POST", "/stream/cam/add", `{"channels":{"0":{"url":"rtsp://localhost/live","on_demand":true,"packet_timeout_seconds":12}}}`, auth...); r.code != 200 {
		t.Fatal(r)
	}
	c, _, err := config.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	ch := c.Effective(c.Streams["cam"].Channels["0"])
	if c.Server.HTTPPassword != "p" || c.Server.ICECredential != "private" || c.Server.LogLevel != "warn" || c.Server.WebRTCPort != 5800 || c.Server.SaveMaxDuration != "45m" || ch.PacketTimeoutSeconds != 12 || ch.RetrySeconds != 4 {
		t.Fatal("settings lost across camera save and restart")
	}
	data, _ = os.ReadFile(e.path)
	restarted := newEnv(t, string(data))
	if r := restarted.do("GET", path, "", auth...); r.code != 200 || !strings.Contains(r.body, `"restart": false`) {
		t.Fatal(r)
	}
}
