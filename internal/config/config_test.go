package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cfg, warnings, err := Parse([]byte(`{
	  "server": {
	    "http_port": "8083",
	    "log_level": "debug",
	    "ice_servers": ["turn:turn.example:3478"],
	    "ice_username": "u",
	    "ice_credential": "p",
	    "ice_candidates": ["203.0.113.7"],
	    "webrtc_port_min": 50000,
	    "webrtc_port_max": 50100,
	    "cross_origin_domains": ["https://app.example"],
	    "token": {"enable": true, "backend": "http://auth.example/check"}
	  },
	  "streams": {
	    "cam": {"name": "Gate", "channels": {"0": {"url": "rtsp://user:pass@10.0.0.2/stream1", "on_demand": true, "debug": true,
	      "insecure_skip_verify": true, "udp": true, "max_viewers": 3}}}
	  }
	}`))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Parse: %v %v", err, warnings)
	}
	if cfg.Server.HTTPPort != ":8083" {
		t.Errorf("bare port not normalized: %q", cfg.Server.HTTPPort)
	}
	s := cfg.Server
	if s.ICEUsername != "u" || s.ICECredential != "p" || s.ICECandidates[0] != "203.0.113.7" ||
		s.WebRTCPortMin != 50000 || s.WebRTCPortMax != 50100 || s.CrossOriginDomains[0] != "https://app.example" ||
		!s.Token.Enable || s.Token.Backend != "http://auth.example/check" {
		t.Errorf("server = %+v", s)
	}
	want := Channel{URL: "rtsp://user:pass@10.0.0.2/stream1", OnDemand: true, Debug: true, InsecureTLS: true, UDP: true, MaxViewers: 3, DisableAudio: true}
	if c := cfg.Streams["cam"].Channels["0"]; !reflect.DeepEqual(c, want) {
		t.Errorf("channel = %+v, want %+v", c, want)
	}
}

// The config.json of master ce4559e is read without changes.
func TestMasterConfig(t *testing.T) {
	cfg, warnings, err := Load("testdata/master-config.json")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(warnings, "\n")
	for _, key := range []string{"rtsp_port", "http_dir", "http_debug", "server.debug", "server.defaults"} {
		if !strings.Contains(got, key) {
			t.Errorf("no warning about %s in %q", key, got)
		}
	}
	if strings.Contains(got, "unknown field") {
		t.Errorf("master keys reported as unknown: %q", got)
	}
	s := cfg.Server
	if !s.HTTPDemo || s.HTTPLogin != "demo" || s.HTTPPassword != "demo" || s.HTTPAuth || s.HTTPPort != ":8083" ||
		s.HTTPSCert != "server.crt" || s.HTTPSKey != "server.key" || s.HTTPSPort != ":443" ||
		s.LogLevel != "debug" || s.Token.Backend != "http://127.0.0.1/test.php" || s.ICEServers[0] != "stun:stun.l.google.com:19302" {
		t.Errorf("server = %+v", s)
	}
	st := cfg.Streams["27aec28e-6181-4753-9acd-0456a75f0289"]
	ch := st.Channels["0"]
	// rtmp:// loads; the channel reports the error once it runs (internal/source).
	if st.Name != "111111111" || ch.URL != "rtmp://171.25.232.10/12d525bc9f014e209c1280bc0d46a87e" || ch.DisableAudio || ch.Debug {
		t.Errorf("stream = %+v", st)
	}
}

func TestAudioAndDefaults(t *testing.T) {
	cfg, _, err := Parse([]byte(`{
	  "streams": {"s": {"channels": {
	    "0": {"url": "rtsp://a"},
	    "1": {"url": "rtsp://b", "audio": true},
	    "2": {"name": "own", "url": "rtsp://c", "max_viewers": 1}
	  }}},
	  "channel_defaults": {"name": "def", "on_demand": true, "audio": true, "max_viewers": 5}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	chs := cfg.Streams["s"].Channels
	if !chs["0"].DisableAudio || chs["1"].DisableAudio {
		t.Errorf("audio: %+v", chs)
	}
	if e := cfg.Effective(chs["0"]); e.DisableAudio || !e.OnDemand || e.MaxViewers != 5 || e.Name != "def" {
		t.Errorf("Effective(0) = %+v", e)
	}
	if e := cfg.Effective(chs["2"]); e.Name != "own" || e.MaxViewers != 1 {
		t.Errorf("Effective(2) = %+v", e)
	}
	noDefaults := &Config{}
	if e := noDefaults.Effective(chs["0"]); !e.DisableAudio || e.OnDemand {
		t.Errorf("Effective without defaults = %+v", e)
	}
}

func TestParseWarnsOnUnknownKeys(t *testing.T) {
	_, warnings, err := Parse([]byte(`{"streams": {"cam": {"channels": {"0": {"url": "rtsp://x", "disable_audio": true}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `"disable_audio"`) {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestParseErrors(t *testing.T) {
	for name, data := range map[string]string{
		"syntax":               `{"streams": }`,
		"no url":               `{"streams": {"cam": {"channels": {"0": {}}}}}`,
		"one port":             `{"server": {"webrtc_port_min": 50000}}`,
		"reversed ports":       `{"server": {"webrtc_port_min": 50010, "webrtc_port_max": 50000}}`,
		"equal ports":          `{"server": {"webrtc_port_min": 50000, "webrtc_port_max": 50000}}`,
		"port and range":       `{"server": {"webrtc_port": 8443, "webrtc_port_min": 50000, "webrtc_port_max": 50100}}`,
		"max_viewers":          `{"streams": {"cam": {"channels": {"0": {"url": "rtsp://x", "max_viewers": -1}}}}}`,
		"log_level":            `{"server": {"log_level": "loud"}}`,
		"save_max_duration":    `{"server": {"save_max_duration": "forever"}}`,
		"save_max_duration -":  `{"server": {"save_max_duration": "-1h"}}`,
		"save_max_per_channel": `{"server": {"save_max_per_channel": -1}}`,
		"save_max_total":       `{"server": {"save_max_total": -1}}`,
	} {
		if _, _, err := Parse([]byte(data)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestCheckStream: the checks Normalize runs at load, used by the API
// before a change reaches the registry.
func TestCheckStream(t *testing.T) {
	c := &Config{}
	if err := c.CheckStream("cam", Stream{Channels: map[string]Channel{"0": {URL: "rtsp://x"}}}); err != nil {
		t.Errorf("valid stream: %v", err)
	}
	if err := c.CheckStream("cam", Stream{}); err != nil {
		t.Errorf("stream without channels: %v", err)
	}
	err := c.CheckStream(" ", Stream{Channels: map[string]Channel{"1": {URL: "rtsp://x", MaxViewers: -1}, "0": {}}})
	want := "config: stream with empty id\n" +
		`config: stream " " channel "0" has no url` + "\n" +
		`config: stream " " channel "1": max_viewers must not be negative`
	if err == nil || err.Error() != want {
		t.Errorf("CheckStream = %v, want\n%s", err, want)
	}
	if err := c.CheckChannel("cam", "0", Channel{URL: "  "}); err == nil {
		t.Error("blank url accepted")
	}
	// channel_defaults count, as at load
	d := &Config{ChannelDefaults: &Channel{URL: "rtsp://default"}}
	if err := d.CheckChannel("cam", "0", Channel{}); err != nil {
		t.Errorf("url from channel_defaults: %v", err)
	}
}

// Authorization is off unless the config turns it on: no demo:demo
// (issues #584, #362).
func TestNoDefaultCredentials(t *testing.T) {
	for _, src := range []string{`{}`, `{"server": {}}`} {
		cfg, _, err := Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if s := cfg.Server; s.HTTPLogin != "" || s.HTTPPassword != "" || s.HTTPAuth {
			t.Errorf("%s: server = %+v", src, s)
		}
	}
	data, err := os.ReadFile("../../config.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if s := cfg.Server; s.HTTPLogin != "" || s.HTTPPassword != "" || s.HTTPAuth || strings.Contains(string(data), "demo:demo") {
		t.Errorf("config.json ships credentials: %+v", s)
	}
}

func TestDefaults(t *testing.T) {
	cfg, _, err := Parse([]byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.HTTPPort != DefaultAddr || cfg.Streams == nil || cfg.ChannelDefaults != nil {
		t.Fatalf("defaults = %+v", cfg)
	}
	for in, want := range map[string]string{"": ":8083", "9000": ":9000", ":9000": ":9000", "127.0.0.1:80": "127.0.0.1:80"} {
		if got := NormalizeAddr(in); got != want {
			t.Errorf("NormalizeAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.json")
	os.WriteFile(path, []byte(`{"streams": {"cam": {"channels": {"0": {"url": "rtsp://x"}}}}}`), 0o600)
	cfg, _, err := Load(path)
	if err != nil || cfg.Streams["cam"].Channels["0"].URL != "rtsp://x" {
		t.Fatalf("Load = %+v, %v", cfg, err)
	}
	if _, _, err := Load(filepath.Join(t.TempDir(), "missing.json")); !os.IsNotExist(err) {
		t.Fatalf("missing file: %v", err)
	}
}

func TestShippedConfigIsValid(t *testing.T) {
	_, warnings, err := Load("../../config.json")
	if err != nil || len(warnings) != 0 {
		t.Fatalf("config.json: %v %v", err, warnings)
	}
}

func TestShippedConfigRoundTrip(t *testing.T) {
	cfg, _, err := Load("../../config.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	again, _, err := Load(path)
	if err != nil || !reflect.DeepEqual(cfg, again) {
		t.Fatalf("round trip:\n%+v\n%+v\n%v", cfg, again, err)
	}
}

// TestSaveLimits: the save/mp4 limits, their defaults and the warning for
// a removed duration cap.
func TestSaveLimits(t *testing.T) {
	for _, tc := range []struct {
		data         string
		dur          time.Duration
		perChan, all int
		warns        bool
	}{
		{`{}`, time.Hour, 2, 16, false},
		{`{"server": {"save_max_duration": "30m", "save_max_per_channel": 1, "save_max_total": 4}}`, 30 * time.Minute, 1, 4, false},
		{`{"server": {"save_max_duration": " 2h ", "save_max_per_channel": 0, "save_max_total": 0}}`, 2 * time.Hour, 2, 16, false},
		{`{"server": {"save_max_duration": "0"}}`, 0, 2, 16, true},
	} {
		cfg, warnings, err := Parse([]byte(tc.data))
		if err != nil {
			t.Fatalf("%s: %v", tc.data, err)
		}
		if (len(warnings) != 0) != tc.warns {
			t.Errorf("%s: warnings %q", tc.data, warnings)
		}
		s := cfg.Server
		if s.SaveMax() != tc.dur || s.SavePerChannel() != tc.perChan || s.SaveTotal() != tc.all {
			t.Errorf("%s: %v %d %d, want %v %d %d", tc.data, s.SaveMax(), s.SavePerChannel(), s.SaveTotal(), tc.dur, tc.perChan, tc.all)
		}
	}
}

// TestTrustedProxies: missing means the local host, [] trusts nobody, a
// bare IP is one address, and an invalid entry fails Normalize. An
// explicit [] survives a save.
func TestTrustedProxies(t *testing.T) {
	for _, tc := range []struct {
		data string
		want []string
	}{
		{`{}`, []string{"127.0.0.1/32", "::1/128"}},
		{`{"server": {"trusted_proxies": []}}`, []string{}},
		{`{"server": {"trusted_proxies": ["10.0.0.0/8", "192.168.1.7", "fd00::1"]}}`, []string{"10.0.0.0/8", "192.168.1.7/32", "fd00::1/128"}},
	} {
		cfg, _, err := Parse([]byte(tc.data))
		if err != nil {
			t.Fatalf("%s: %v", tc.data, err)
		}
		got, err := cfg.Server.Proxies()
		if err != nil {
			t.Fatal(err)
		}
		gs := []string{}
		for _, p := range got {
			gs = append(gs, p.String())
		}
		if !reflect.DeepEqual(gs, tc.want) {
			t.Errorf("%s: %v, want %v", tc.data, gs, tc.want)
		}
	}
	for _, bad := range []string{`"10.0.0.0/33"`, `"example.com"`, `""`} {
		if _, _, err := Parse([]byte(`{"server": {"trusted_proxies": [` + bad + `]}}`)); err == nil || !strings.Contains(err.Error(), "trusted_proxies") {
			t.Errorf("%s: err %v", bad, err)
		}
	}

	cfg, _, err := Parse([]byte(`{"server": {"trusted_proxies": []}}`))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"trusted_proxies": []`) {
		t.Errorf("saved file lost the empty list:\n%s", data)
	}
}

// TestTokenCacheTTL: empty is 10s, "0" turns the cache off, garbage and
// negative durations fail.
func TestTokenCacheTTL(t *testing.T) {
	for data, want := range map[string]time.Duration{
		`{}`: 10 * time.Second,
		`{"server": {"token": {"cache_ttl": "3s"}}}`: 3 * time.Second,
		`{"server": {"token": {"cache_ttl": "0"}}}`:  0,
	} {
		cfg, _, err := Parse([]byte(data))
		if err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		if got := cfg.Server.Token.TTL(); got != want {
			t.Errorf("%s: %v, want %v", data, got, want)
		}
	}
	for _, bad := range []string{`"soon"`, `"-1s"`} {
		if _, _, err := Parse([]byte(`{"server": {"token": {"cache_ttl": ` + bad + `}}}`)); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}
