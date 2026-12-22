package server

import (
	"encoding/json"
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

func TestICESettings(t *testing.T) {
	const initial = `{"server":{"http_demo":true,"http_login":"u","http_password":"p","ice_servers":["stun:127.0.0.1:9","turn:localhost:3478"],"ice_username":"relay","ice_credential":"old-secret","ice_candidates":["192.0.2.1"]}}`
	e := newEnv(t, initial)
	hdr := []string{"Authorization", basicUP, "Origin", "http://example.com", "X-RTSPtoWeb-Settings", "1"}
	request := func(body string, want int) {
		t.Helper()
		method := "POST"
		if body == "" {
			method = "GET"
		}
		r := e.do(method, "/server/settings", body, hdr...)
		if r.code != want || strings.Contains(r.body, "secret") || strings.Contains(r.body, "ice_credential") {
			t.Fatalf("status %d, wanted %d or sensitive response", r.code, want)
		}
	}
	read := func() *config.Server {
		t.Helper()
		cfg, _, err := config.Load(e.path)
		if err != nil {
			t.Fatal(err)
		}
		return &cfg.Server
	}
	request("", 200)
	for _, bad := range []string{
		`{"ice_servers":["stun:localhost","turn:user:secret@localhost"]}`,
		`{"ice_servers":["turn:localhost:65536"]}`,
		`{"ice_servers":["https://invalid"]}`,
		`{"ice_servers":["stun:localhost?key=secret"]}`,
		`{"ice_candidates":["127.0.0.1","invalid"]}`,
		`{"clear_ice_credential":true}`,
		`{"ice_credential":null}`,
		`{"ice_username":""}`,
		`{"ice_servers":[],"ice_credential":"new-secret","clear_ice_credential":true}`,
	} {
		request(bad, 400)
	}
	if data, _ := os.ReadFile(e.path); string(data) != initial {
		t.Fatal("invalid update changed disk")
	}
	request(`{"ice_servers":["stun:localhost:3478","turns:localhost:5349?transport=tcp"],"ice_credential":"","ice_candidates":["2001:db8::1"]}`, 200)
	if read().ICECredential != "old-secret" || e.srv.opts.Config.Server.ICEServers[0] != "stun:127.0.0.1:9" || e.srv.opts.Config.Server.ICECandidates[0] != "192.0.2.1" {
		t.Fatal("blank password or slice isolation")
	}
	request(`{"ice_credential":"new-secret","ice_username":"relay2"}`, 200)
	if c := read(); c.ICECredential != "new-secret" || c.ICEUsername != "relay2" || c.ICECandidates[0] != "2001:db8::1" {
		t.Fatal("replacement failed")
	}
	data, _ := os.ReadFile(e.path)
	restarted := newEnv(t, string(data))
	html := restarted.do("GET", "/ui/multiview", "").body
	if !strings.Contains(html, "stun:localhost:3478") || strings.Contains(html, "turns:") || strings.Contains(html, "new-secret") || strings.Contains(html, "relay2") {
		t.Fatal("browser ICE isolation")
	}
	request(`{"ice_servers":[],"clear_ice_credential":true}`, 200)
	if c := read(); c.ICECredential != "" || len(browserSTUN(c.ICEServers)) != 0 {
		t.Fatal("clear failed")
	}
	legacy := newEnv(t, `{"server":{"http_login":"u","http_password":"p","ice_servers":["turn:u:secret@localhost"]}}`)
	if strings.Contains(legacy.do("GET", "/server/settings", "", hdr...).body, "secret") {
		t.Fatal("legacy URL leaked")
	}
}

func TestRTSPSessionTiming(t *testing.T) {
	e := newEnv(t, `{"channel_defaults":{"rtsp_setup_seconds":45},"streams":{}}`)
	for _, body := range []string{`{"channels":{"0":{"url":"rtsp://localhost/live","rtsp_setup_seconds":121}}}`, `{"channels":{"0":{"url":"rtsp://localhost/live","rtsp_keep_alive_seconds":-1}}}`} {
		if r := e.do("POST", "/stream/cam/add", body); r.code == 200 {
			t.Fatalf("invalid timing accepted: %s", body)
		}
	}
	if r := e.do("POST", "/stream/cam/add", `{"channels":{"0":{"url":"rtsp://localhost/live","on_demand":true,"rtsp_describe_wildcard":true,"rtsp_keep_alive_seconds":5}}}`); r.code != 200 {
		t.Fatal(r)
	}
	c, _, err := config.Load(e.path)
	if err != nil {
		t.Fatal(err)
	}
	ch := c.Effective(c.Streams["cam"].Channels["0"])
	if !ch.RTSPDescribeWildcard || ch.RTSPSetupSeconds != 45 || ch.RTSPKeepAliveSeconds != 5 {
		t.Fatal("lost inherited setup or explicit keep-alive")
	}
	if r := e.do("GET", "/stream/cam/info", ""); r.code != 200 || !strings.Contains(r.body, `"rtsp_describe_wildcard": true`) || !strings.Contains(r.body, `"rtsp_keep_alive_seconds": 5`) {
		t.Fatal(r)
	}
}

func TestProtectedSettings(t *testing.T) {
	t.Setenv("RTSPTOWEB_CONFIG_KEY", "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	path := t.TempDir() + "/settings"
	raw, err := config.ProtectFile([]byte(`{"server":{"http_password":"example"},"streams":{},"plugin":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = saveSettings(path, map[string]json.RawMessage{"log_level": []byte(`"warn"`)}); err != nil {
		t.Fatal(err)
	}
	raw, err = os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "example") {
		t.Fatal("plaintext settings")
	}
	data, err := config.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "example") || !strings.Contains(string(data), "plugin") || !strings.Contains(string(data), "warn") {
		t.Fatal("settings lost")
	}
}
