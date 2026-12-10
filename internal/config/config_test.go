package config

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFixtureChannelsTokenHTTPSPorts(t *testing.T) {
	cfg, warnings, err := Load(filepath.Join("testdata", "config.json"))
	if err != nil {
		t.Fatalf("load fixture: %v", err)
	}

	if cfg.Server.Debug != true {
		t.Fatal("debug")
	}
	if cfg.Server.LogLevel != slog.LevelDebug {
		t.Fatalf("log level %v", cfg.Server.LogLevel)
	}
	if cfg.Server.HTTPAuth || !cfg.Server.HTTPDemo {
		t.Fatalf("http auth/demo %+v", cfg.Server)
	}
	if cfg.Server.HTTPLogin != "demo" || cfg.Server.HTTPPassword != "demo" {
		t.Fatalf("http credentials %+v", cfg.Server)
	}
	if cfg.Server.HTTPPort != ":8083" || cfg.Server.RTSPPort != ":5541" {
		t.Fatalf("ports %+v", cfg.Server)
	}
	if cfg.Server.HTTPS || cfg.Server.HTTPSAutoTLS || cfg.Server.HTTPSAutoTLSName != "" {
		t.Fatalf("https %+v", cfg.Server)
	}
	if cfg.Server.HTTPSPort != ":443" || cfg.Server.HTTPSCert != "server.crt" || cfg.Server.HTTPSKey != "server.key" {
		t.Fatalf("https material %+v", cfg.Server)
	}
	if cfg.Server.Token.Enable || cfg.Server.Token.Backend != "http://127.0.0.1/test.php" {
		t.Fatalf("token %+v", cfg.Server.Token)
	}
	if len(cfg.Server.ICEServers) != 1 || cfg.Server.ICEServers[0] != "stun:stun.l.google.com:19302" {
		t.Fatalf("ice %+v", cfg.Server.ICEServers)
	}
	if cfg.Server.WebRTCPort != nil || cfg.Server.WebRTCPortMin != nil || cfg.Server.WebRTCPortMax != nil {
		t.Fatal("old fixture set a webrtc port")
	}

	stream, ok := cfg.Streams["fixture-stream"]
	if !ok || stream.Name != "fixture" {
		t.Fatalf("stream %+v ok=%v", stream, ok)
	}
	ch0 := stream.Channels["0"]
	if ch0.URL != "rtsp://127.0.0.1/fixture" || ch0.Debug || !ch0.Audio || ch0.UDP {
		t.Fatalf("channel 0 %+v", ch0)
	}
	ch1 := stream.Channels["1"]
	if ch1.Name != "second" || !ch1.OnDemand || !ch1.InsecureSkipVerify || !ch1.Audio || ch1.UDP {
		t.Fatalf("channel 1 %+v", ch1)
	}

	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	if !cfg.ChannelDefaults.Audio || cfg.ChannelDefaults.UDP || cfg.ChannelDefaults.Debug {
		t.Fatalf("defaults %+v", cfg.ChannelDefaults)
	}
}

func TestRepositoryConfigJSON(t *testing.T) {
	cfg, warnings, err := Load(filepath.Join("..", "..", "config.json"))
	if err != nil {
		t.Fatalf("load repository config.json: %v", err)
	}
	if cfg.Server.Debug != true || cfg.Server.LogLevel != slog.LevelDebug {
		t.Fatalf("logging debug=%v level=%v", cfg.Server.Debug, cfg.Server.LogLevel)
	}
	if cfg.Server.HTTPPort != ":8083" || cfg.Server.HTTPSPort != ":443" || cfg.Server.RTSPPort != ":5541" {
		t.Fatalf("ports %+v", cfg.Server)
	}
	if cfg.Server.HTTPS || cfg.Server.HTTPSCert != "server.crt" || cfg.Server.HTTPSKey != "server.key" {
		t.Fatalf("https %+v", cfg.Server)
	}
	if cfg.Server.Token.Enable || cfg.Server.Token.Backend != "http://127.0.0.1/test.php" {
		t.Fatalf("token %+v", cfg.Server.Token)
	}
	if cfg.Server.WebRTCPort != nil || cfg.Server.WebRTCPortMin != nil || cfg.Server.WebRTCPortMax != nil {
		t.Fatal("repository file set a webrtc port mode")
	}
	stream, ok := cfg.Streams["27aec28e-6181-4753-9acd-0456a75f0289"]
	if !ok {
		t.Fatal("missing repository stream")
	}
	ch := stream.Channels["0"]
	if !ch.Audio || ch.Debug || ch.UDP {
		t.Fatalf("repository channel %+v", ch)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	if !cfg.ChannelDefaults.Audio || cfg.ChannelDefaults.UDP {
		t.Fatalf("defaults %+v", cfg.ChannelDefaults)
	}
}

func TestServerDefaults(t *testing.T) {
	t.Run("alone", func(t *testing.T) {
		cfg, warnings, err := Parse([]byte(`{
			"server": {"defaults": {"audio": true, "udp": true}},
			"streams": {"s": {"channels": {"0": {"url": "rtsp://127.0.0.1/a"}, "1": {"audio": false}}}}
		}`))
		if err != nil {
			t.Fatal(err)
		}
		if len(warnings) != 0 {
			t.Fatalf("warnings %v", warnings)
		}
		if !cfg.ChannelDefaults.Audio || !cfg.ChannelDefaults.UDP {
			t.Fatalf("defaults %+v", cfg.ChannelDefaults)
		}
		kept := cfg.Streams["s"].Channels["0"]
		if !kept.Audio || !kept.UDP || kept.URL != "rtsp://127.0.0.1/a" {
			t.Fatalf("inherited %+v", kept)
		}
		over := cfg.Streams["s"].Channels["1"]
		if over.Audio || !over.UDP {
			t.Fatalf("override %+v", over)
		}
	})
	t.Run("root wins", func(t *testing.T) {
		cfg, warnings, err := Parse([]byte(`{
			"channel_defaults": {"audio": false, "on_demand": true},
			"server": {"defaults": {"audio": true, "udp": true}}
		}`))
		if err != nil {
			t.Fatal(err)
		}
		if len(warnings) != 0 {
			t.Fatalf("warnings %v", warnings)
		}
		if cfg.ChannelDefaults.Audio || !cfg.ChannelDefaults.OnDemand || cfg.ChannelDefaults.UDP {
			t.Fatalf("defaults %+v", cfg.ChannelDefaults)
		}
	})
	t.Run("root wins still reads", func(t *testing.T) {
		cfg, warnings, err := Parse([]byte(`{
			"channel_defaults": {"audio": true},
			"server": {"defaults": {"audio": false, "udp": true, "nope": true}}
		}`))
		if err != nil {
			t.Fatal(err)
		}
		if paths := warningPaths(warnings); len(paths) != 1 || paths[0] != "server.defaults.nope" {
			t.Fatalf("warnings %v", paths)
		}
		if !cfg.ChannelDefaults.Audio || cfg.ChannelDefaults.UDP {
			t.Fatalf("defaults %+v", cfg.ChannelDefaults)
		}
	})
	t.Run("bad value", func(t *testing.T) {
		_, warnings, err := Parse([]byte(`{"channel_defaults":{"audio":true},"server":{"defaults":[]}}`))
		if err == nil {
			t.Fatal("expected error")
		}
		if len(warnings) != 0 {
			t.Fatalf("warnings %v", warnings)
		}
	})
}

func TestChannelDefaults(t *testing.T) {
	const body = `{
		"channel_defaults": {
			"audio": true,
			"on_demand": true,
			"insecure_skip_verify": true,
			"debug": true,
			"udp": true,
			"url": "rtsp://127.0.0.1/default"
		},
		"streams": {
			"s": {
				"channels": {
					"0": {"name": "keep-default"},
					"1": {
						"name": "override",
						"url": "rtsp://127.0.0.1/own",
						"audio": false,
						"on_demand": false,
						"insecure_skip_verify": false,
						"debug": false,
						"udp": false
					}
				}
			}
		}
	}`
	cfg, warnings, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	if !cfg.ChannelDefaults.Audio || !cfg.ChannelDefaults.UDP || !cfg.ChannelDefaults.InsecureSkipVerify {
		t.Fatalf("defaults %+v", cfg.ChannelDefaults)
	}
	kept := cfg.Streams["s"].Channels["0"]
	if kept.Name != "keep-default" || kept.URL != "rtsp://127.0.0.1/default" || !kept.Audio || !kept.OnDemand || !kept.InsecureSkipVerify || !kept.Debug || !kept.UDP {
		t.Fatalf("defaulted channel %+v", kept)
	}
	over := cfg.Streams["s"].Channels["1"]
	if over.URL != "rtsp://127.0.0.1/own" || over.Audio || over.OnDemand || over.InsecureSkipVerify || over.Debug || over.UDP {
		t.Fatalf("overridden channel %+v", over)
	}
}

func TestUDPDefaultsFalse(t *testing.T) {
	cases := []struct {
		name string
		body string
		want bool
	}{
		{name: "omitted", body: `{"streams":{"s":{"channels":{"0":{"url":"rtsp://127.0.0.1/a"}}}}}`, want: false},
		{name: "explicit false", body: `{"streams":{"s":{"channels":{"0":{"udp":false}}}}}`, want: false},
		{name: "explicit true", body: `{"streams":{"s":{"channels":{"0":{"udp":true}}}}}`, want: true},
		{name: "default true", body: `{"channel_defaults":{"udp":true},"streams":{"s":{"channels":{"0":{"url":"rtsp://127.0.0.1/a"}}}}}`, want: true},
		{name: "default true channel false", body: `{"channel_defaults":{"udp":true},"streams":{"s":{"channels":{"0":{"udp":false}}}}}`, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, warnings, err := Parse([]byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if len(warnings) != 0 {
				t.Fatalf("warnings %v", warnings)
			}
			if got := cfg.Streams["s"].Channels["0"].UDP; got != tc.want {
				t.Fatalf("udp %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOldFileWithoutNewKeys(t *testing.T) {
	const body = `{
		"server": {
			"debug": true,
			"log_level": "info",
			"http_port": ":8083",
			"https": false,
			"rtsp_port": ":5541",
			"token": {"enable": false, "backend": "http://127.0.0.1/old"}
		},
		"streams": {
			"demo": {
				"name": "demo",
				"channels": {"0": {"url": "rtsp://127.0.0.1/old", "audio": true}}
			}
		},
		"channel_defaults": {"on_demand": false}
	}`
	cfg, warnings, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	if cfg.Server.WebRTCPort != nil || cfg.Server.WebRTCPortMin != nil || cfg.Server.WebRTCPortMax != nil {
		t.Fatal("new port key was set")
	}
	ch := cfg.Streams["demo"].Channels["0"]
	if ch.UDP || !ch.Audio || ch.URL != "rtsp://127.0.0.1/old" {
		t.Fatalf("channel %+v", ch)
	}
	if cfg.Server.LogLevel != slog.LevelInfo || !cfg.Server.Debug {
		t.Fatalf("logging %+v", cfg.Server)
	}
}

func TestHTTPSAndToken(t *testing.T) {
	const body = `{
		"server": {
			"https": true,
			"https_port": ":8443",
			"https_cert": "fixture.crt",
			"https_key": "fixture.key",
			"https_auto_tls": true,
			"https_auto_tls_name": "cams.example",
			"token": {"enable": true, "backend": "http://127.0.0.1/auth"}
		}
	}`
	cfg, warnings, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	s := cfg.Server
	if !s.HTTPS || s.HTTPSPort != ":8443" || s.HTTPSCert != "fixture.crt" || s.HTTPSKey != "fixture.key" {
		t.Fatalf("https %+v", s)
	}
	if !s.HTTPSAutoTLS || s.HTTPSAutoTLSName != "cams.example" {
		t.Fatalf("auto tls %+v", s)
	}
	if !s.Token.Enable || s.Token.Backend != "http://127.0.0.1/auth" {
		t.Fatalf("token %+v", s.Token)
	}
}

func TestPorts(t *testing.T) {
	t.Run("range", func(t *testing.T) {
		cfg, _, err := Parse([]byte(`{"server":{"http_port":":8083","https_port":":443","rtsp_port":":5541","webrtc_port_min":40000,"webrtc_port_max":40010}}`))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Server.HTTPPort != ":8083" || cfg.Server.HTTPSPort != ":443" || cfg.Server.RTSPPort != ":5541" {
			t.Fatalf("listen %+v", cfg.Server)
		}
		if cfg.Server.WebRTCPort != nil || *cfg.Server.WebRTCPortMin != 40000 || *cfg.Server.WebRTCPortMax != 40010 {
			t.Fatalf("webrtc %+v %v %v", cfg.Server.WebRTCPort, cfg.Server.WebRTCPortMin, cfg.Server.WebRTCPortMax)
		}
	})
	t.Run("single", func(t *testing.T) {
		cfg, _, err := Parse([]byte(`{"server":{"webrtc_port":8443}}`))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Server.WebRTCPort == nil || *cfg.Server.WebRTCPort != 8443 {
			t.Fatalf("port %v", cfg.Server.WebRTCPort)
		}
		if cfg.Server.WebRTCPortMin != nil || cfg.Server.WebRTCPortMax != nil {
			t.Fatal("range was set")
		}
	})
	t.Run("equal range", func(t *testing.T) {
		cfg, _, err := Parse([]byte(`{"server":{"webrtc_port_min":1000,"webrtc_port_max":1000}}`))
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Server.WebRTCPort != nil || *cfg.Server.WebRTCPortMin != 1000 || *cfg.Server.WebRTCPortMax != 1000 {
			t.Fatal("equal range")
		}
	})
}

func TestWebRTCPortExclusive(t *testing.T) {
	bodies := []string{
		`{"server":{"webrtc_port":1,"webrtc_port_min":2}}`,
		`{"server":{"webrtc_port":1,"webrtc_port_max":2}}`,
		`{"server":{"webrtc_port":0,"webrtc_port_min":0,"webrtc_port_max":0}}`,
	}
	for _, body := range bodies {
		_, _, err := Parse([]byte(body))
		if !errors.Is(err, ErrExclusiveWebRTCPort) {
			t.Fatalf("body %s err %v", body, err)
		}
	}
	_, _, err := Parse([]byte(`{"server":{"webrtc_port_min":50,"webrtc_port_max":10}}`))
	if err == nil || !strings.Contains(err.Error(), "greater than") {
		t.Fatalf("range err %v", err)
	}
}

func TestUnknownKeyWarns(t *testing.T) {
	const body = `{
		"nope": true,
		"server": {"http_port": ":1", "also_nope": 1, "http_dir": "web", "http_debug": true},
		"streams": {"a": {"channels": {"0": {"url": "rtsp://127.0.0.1/a", "weird": true}}}}
	}`
	cfg, warnings, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.HTTPPort != ":1" || cfg.Streams["a"].Channels["0"].URL != "rtsp://127.0.0.1/a" {
		t.Fatalf("parsed config was dropped: %+v", cfg)
	}
	want := []string{"nope", "server.also_nope", "streams.a.channels.0.weird"}
	if got := warningPaths(warnings); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("warnings %v", got)
	}
}

func TestBrokenFile(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "truncated", body: `{`},
		{name: "array", body: `[]`},
		{name: "empty", body: ``},
		{name: "blank", body: " \n\t"},
		{name: "null", body: `null`},
		{name: "trailing", body: `{"server":{}} trailing`},
		{name: "bad https", body: `{"server":{"https":"yes"}}`},
		{name: "bad level", body: `{"server":{"log_level":"verbose"}}`},
		{name: "bad port", body: `{"server":{"webrtc_port":":8443"}}`},
		{name: "null server", body: `{"server":null}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, warnings, err := Parse([]byte(tc.body))
			if err == nil {
				t.Fatal("expected error")
			}
			if cfg.Server.HTTPPort != "" || len(cfg.Streams) != 0 || len(warnings) != 0 {
				t.Fatalf("partial result cfg=%+v warnings=%v", cfg, warnings)
			}
		})
	}
}

func TestLogLevels(t *testing.T) {
	cases := []struct {
		name  string
		level slog.Level
	}{
		{name: "trace", level: LevelTrace},
		{name: "TRACE", level: LevelTrace},
		{name: "debug", level: slog.LevelDebug},
		{name: "info", level: slog.LevelInfo},
		{name: "warn", level: slog.LevelWarn},
		{name: "warning", level: slog.LevelWarn},
		{name: "WARNING", level: slog.LevelWarn},
		{name: "error", level: slog.LevelError},
		{name: "fatal", level: LevelFatal},
		{name: "panic", level: LevelPanic},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := `{"server":{"debug":false,"log_level":"` + tc.name + `"}}`
			cfg, _, err := Parse([]byte(body))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Server.Debug {
				t.Fatal("debug")
			}
			if cfg.Server.LogLevel != tc.level {
				t.Fatalf("level %v want %v", cfg.Server.LogLevel, tc.level)
			}
		})
	}

	cfg, _, err := Parse([]byte(`{"server":{"debug":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Server.Debug || cfg.Server.LogLevel != slog.LevelInfo {
		t.Fatalf("omitted log_level %+v level %v", cfg.Server.Debug, cfg.Server.LogLevel)
	}
}

func TestICE(t *testing.T) {
	const body = `{
		"server": {
			"ice_servers": ["stun:stun.example:19302"],
			"ice_username": "fixture-user",
			"ice_credential": "fixture-credential",
			"ice_candidates": ["127.0.0.1:5000"]
		}
	}`
	cfg, warnings, err := Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	s := cfg.Server
	if len(s.ICEServers) != 1 || s.ICEServers[0] != "stun:stun.example:19302" {
		t.Fatalf("servers %v", s.ICEServers)
	}
	if s.ICEUsername != "fixture-user" || s.ICECredential != "fixture-credential" {
		t.Fatalf("auth %q %q", s.ICEUsername, s.ICECredential)
	}
	if len(s.ICECandidates) != 1 || s.ICECandidates[0] != "127.0.0.1:5000" {
		t.Fatalf("candidates %v", s.ICECandidates)
	}
}

func TestIgnoredKeysAreNotExported(t *testing.T) {
	cfg, warnings, err := Parse([]byte(`{"server":{"http_dir":"secret-web","http_debug":true,"http_port":":9"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	if cfg.Server.HTTPPort != ":9" {
		t.Fatalf("port %s", cfg.Server.HTTPPort)
	}
	typ := reflect.TypeOf(cfg.Server)
	for _, name := range []string{"HTTPDir", "HTTPDebug"} {
		if _, ok := typ.FieldByName(name); ok {
			t.Fatalf("exported %s", name)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, _, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err %v", err)
	}
}

func warningPaths(warnings []Warning) []string {
	paths := make([]string, len(warnings))
	for i, w := range warnings {
		paths[i] = w.Path
	}
	return paths
}
