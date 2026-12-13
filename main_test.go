package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestLoadConfigFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cams.json")
	os.WriteFile(path, []byte(`{"server": {"http_port": "9000", "rtsp_port": ":5541"}, "streams": {"cam": {"channels": {"0": {"url": "rtsp://x"}}}}}`), 0o600)
	var stderr bytes.Buffer
	cfg, got, err := loadConfig([]string{"-config", path}, &stderr)
	if err != nil || got != path || cfg.Server.HTTPPort != ":9000" || cfg.Streams["cam"].Channels["0"].URL != "rtsp://x" {
		t.Fatalf("loadConfig = %+v, %q, %v", cfg, got, err)
	}
	if !strings.Contains(stderr.String(), "rtsp_port") {
		t.Errorf("no warning about rtsp_port: %q", stderr.String())
	}
}

func TestLoadConfigDefaultPath(t *testing.T) {
	t.Chdir(t.TempDir())
	if _, _, err := loadConfig(nil, io.Discard); err == nil {
		t.Fatal("missing config.json accepted")
	}
	os.WriteFile("config.json", []byte(`{}`), 0o600)
	if _, path, err := loadConfig(nil, io.Discard); err != nil || path != "config.json" {
		t.Fatalf("loadConfig = %q, %v", path, err)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`{"streams": `), 0o600)
	for _, args := range [][]string{
		{"-config", filepath.Join(dir, "nope.json")},
		{"-config", bad},
		{"-no_such_flag"},
	} {
		if _, _, err := loadConfig(args, io.Discard); err == nil {
			t.Errorf("%v: no error", args)
		}
	}
}

func TestRunShutdown(t *testing.T) {
	addr := freeAddr(t)
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"server": {"http_port": "`+addr+`"}}`), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- run(ctx, []string{"-config", path}, io.Discard) }()
	waitListening(t, addr)
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("run = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop")
	}
}

func TestRunPortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"server": {"http_port": "`+ln.Addr().String()+`"}}`), 0o600)
	if err := run(context.Background(), []string{"-config", path}, io.Discard); err == nil {
		t.Fatal("busy port accepted")
	}
}

// A busy webrtc_port stops the start, as in RTSPtoWebRTC.
func TestRunWebRTCPortInUse(t *testing.T) {
	ln, err := net.ListenTCP("tcp", &net.TCPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"server": {"http_port": "`+freeAddr(t)+`", "webrtc_port": `+strconv.Itoa(port)+`}}`), 0o600)
	err = run(context.Background(), []string{"-config", path}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "webrtc_port") {
		t.Fatalf("busy webrtc_port: %v", err)
	}
}

func freeAddr(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func waitListening(t *testing.T, addr string) {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s not listening", addr)
}

// The -debug flag of master is accepted in any form and only warns.
func TestLoadConfigOldDebugFlag(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{}`), 0o600)
	for _, args := range [][]string{
		{"-debug", "-config", path},
		{"-debug=true", "-config", path},
		{"--debug=false", "--config=" + path},
		{"-config", path, "-debug"},
	} {
		var stderr bytes.Buffer
		if _, _, err := loadConfig(args, &stderr); err != nil {
			t.Errorf("%v: %v", args, err)
			continue
		}
		if !strings.Contains(stderr.String(), "-debug is ignored") {
			t.Errorf("%v: no warning in %q", args, stderr.String())
		}
	}
	var stderr bytes.Buffer
	if _, _, err := loadConfig([]string{"-config", path}, &stderr); err != nil || strings.Contains(stderr.String(), "-debug") {
		t.Errorf("warning without -debug: %q, %v", stderr.String(), err)
	}
}

// "-debug false" leaves "false" and everything after it unparsed; that is
// an error, not a silently ignored -config.
func TestLoadConfigExtraArgs(t *testing.T) {
	t.Chdir(t.TempDir())
	os.WriteFile("config.json", []byte(`{}`), 0o600)
	path := filepath.Join(t.TempDir(), "other.json")
	os.WriteFile(path, []byte(`{}`), 0o600)
	for _, args := range [][]string{{"-debug", "false", "-config", path}, {"-config", path, "extra"}} {
		if _, _, err := loadConfig(args, io.Discard); err == nil || !strings.Contains(err.Error(), "unexpected arguments") {
			t.Errorf("%v: err = %v", args, err)
		}
	}
}

// Channels from the config start with run and stop with it: a camera that
// refuses the connection does not hold up shutdown.
func TestRunWithStreams(t *testing.T) {
	addr := freeAddr(t)
	cam := freeAddr(t) // nothing listens there
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"server": {"http_port": "`+addr+`"}, "streams": {"cam": {"channels": {"0": {"url": "rtsp://`+cam+`/a"}, "1": {"url": "rtmp://`+cam+`/live", "on_demand": true}}}}}`), 0o600)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- run(ctx, []string{"-config", path}, io.Discard) }()
	waitListening(t, addr)
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("run = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop")
	}
}

// TestRunAPISavesToConfig: a stream added through the API with a URL that
// has ? and & is saved to the -config file and is there, unchanged, after
// a restart (issues #398, #473, #367).
func TestRunAPISavesToConfig(t *testing.T) {
	const camURL = "rtsp://admin:pw@127.0.0.1:1/cam/realmonitor?channel=1&subtype=0"
	const masked = "rtsp://admin:***@127.0.0.1:1/cam/realmonitor?channel=1&subtype=0"
	path := filepath.Join(t.TempDir(), "my.json")
	start := func() (string, func()) {
		addr := freeAddr(t)
		cfg, _ := os.ReadFile(path)
		if len(cfg) == 0 {
			cfg = []byte(`{"server": {}, "streams": {}}`)
		}
		var m map[string]any
		if err := json.Unmarshal(cfg, &m); err != nil {
			t.Fatal(err)
		}
		m["server"].(map[string]any)["http_port"] = addr
		cfg, _ = json.Marshal(m)
		os.WriteFile(path, cfg, 0o600)
		ctx, cancel := context.WithCancel(context.Background())
		errc := make(chan error, 1)
		go func() { errc <- run(ctx, []string{"-config", path}, io.Discard) }()
		waitListening(t, addr)
		return "http://" + addr, func() {
			cancel()
			if err := <-errc; err != nil {
				t.Errorf("run = %v", err)
			}
		}
	}

	base, stop := start()
	body := `{"name":"cam","channels":{"0":{"url":"` + camURL + `","on_demand":true}}}`
	resp, err := http.Post(base+"/stream/cam/add", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add: %d", resp.StatusCode)
	}
	stop()
	if saved, _ := os.ReadFile(path); !bytes.Contains(saved, []byte(camURL)) {
		t.Fatalf("config not saved with the URL as typed:\n%s", saved)
	}

	base, stop = start()
	defer stop()
	resp, err = http.Get(base + "/stream/cam/channel/0/info")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !bytes.Contains(data, []byte(`"url": "`+masked+`"`)) {
		t.Errorf("after restart: %s", data)
	}
}
