//go:build parity

package parity

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// item01: -config, exit codes for a missing or broken config and a busy port.
func item01Config(t *testing.T) {
	t.Parallel()
	t.Run("missing_config_exit_1", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		s := startServerOpts(t, nil, serverOpts{dir: dir, configPath: filepath.Join(dir, "nope.json"), noWait: true})
		code, exited := s.WaitExit(15 * time.Second)
		if !exited || code != 1 {
			t.Fatalf("exited=%v code=%d, want exit 1\n%s", exited, code, s.Logs())
		}
	})
	t.Run("broken_config_exit_1", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		p := filepath.Join(dir, "bad.json")
		os.WriteFile(p, []byte(`{"server": {"http_port": `), 0o644)
		s := startServerOpts(t, nil, serverOpts{dir: dir, configPath: p, noWait: true})
		code, exited := s.WaitExit(15 * time.Second)
		if !exited || code != 1 {
			t.Fatalf("exited=%v code=%d, want exit 1\n%s", exited, code, s.Logs())
		}
	})
	t.Run("busy_port_exit_1", func(t *testing.T) {
		t.Parallel()
		cfg := newConfig(t)
		l, err := net.Listen("tcp", cfg.Server()["http_port"].(string))
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		s := startServerOpts(t, cfg, serverOpts{noWait: true})
		code, exited := s.WaitExit(15 * time.Second)
		if !exited || code != 1 {
			t.Fatalf("exited=%v code=%d, want exit 1\n%s", exited, code, s.Logs())
		}
	})
	t.Run("config_flag_path_is_used", func(t *testing.T) {
		t.Parallel()
		cfg := newConfig(t)
		cfg.AddStream("from_flag", "flag", map[string]map[string]any{"0": {"url": "rtsp://127.0.0.1:1/x", "on_demand": true}})
		p := filepath.Join(t.TempDir(), "etc", "rtsp", "my-config.json")
		s := startServerOpts(t, cfg, serverOpts{configPath: p})
		r := s.API("GET", "/streams", nil)
		if r.Code != 200 || !strings.Contains(string(r.Body), "from_flag") {
			t.Fatalf("GET /streams %d %s", r.Code, r.Body)
		}
	})
	t.Run("help_flags", func(t *testing.T) {
		t.Parallel()
		out, _ := exec.Command(binPath, "-h").CombinedOutput()
		if !strings.Contains(string(out), "-config") {
			t.Errorf("-h does not list -config:\n%s", out)
		}
		if !strings.Contains(string(out), "-debug") {
			t.Errorf("-h does not list -debug (kept for old command lines):\n%s", out)
		}
	})
	t.Run("extra_positional_args", func(t *testing.T) {
		t.Parallel()
		cfg := newConfig(t)
		s := startServerOpts(t, cfg, serverOpts{extraArgs: []string{"-debug", "false"}, noWait: true})
		code, exited := s.WaitExit(5 * time.Second)
		if positionalArgsRejected {
			if !exited || code == 0 {
				t.Errorf("extra positional argument: exited=%v code=%d, want a non-zero exit (Table 6)", exited, code)
			}
			return
		}
		if exited {
			t.Errorf("master exited (code %d) on an extra positional argument; it ignores it\n%s", code, s.Logs())
		}
	})
	t.Run("debug_flag_accepted", func(t *testing.T) {
		t.Parallel()
		s := startServerOpts(t, newConfig(t), serverOpts{extraArgs: []string{"-debug"}})
		if r := doReqNoFatal(s.Base + "/"); r.Code == 0 {
			t.Errorf("server with -debug does not answer HTTP")
		}
		s.Stop()
		if code, exited := s.WaitExit(time.Second); !exited || code != 0 {
			t.Errorf("exit after SIGTERM with -debug: exited=%v code=%d, want 0", exited, code)
		}
		if got := logHasWarningFor(s.Logs(), "-debug"); got != debugFlagWarns {
			t.Errorf("warning about -debug in logs = %v, want %v (Table 6)\n%s", got, debugFlagWarns, tail(s.Logs(), 2000))
		}
	})
	t.Run("legacy_keys_warning", func(t *testing.T) {
		t.Parallel()
		skipUnless(t, legacyKeyWarning, "Table 6 legacyKeyWarning")
		cfg := newConfig(t)
		srv := cfg.Server()
		srv["rtsp_port"] = fmt.Sprintf("127.0.0.1:%d", freePort(t))
		srv["http_dir"] = "web"
		srv["http_debug"] = false
		srv["debug"] = true
		srv["defaults"] = map[string]any{"audio": true}
		s := startServer(t, cfg)
		time.Sleep(500 * time.Millisecond)
		logs := s.Logs()
		for _, k := range append(append([]string{}, deadServerKeys...), "defaults") {
			if !logHasWarningFor(logs, k) {
				t.Errorf("no warning for old key %q in logs", k)
			}
		}
	})
}

func logHasWarningFor(logs, key string) bool {
	for _, line := range strings.Split(logs, "\n") {
		l := strings.ToLower(line)
		if strings.Contains(l, "warn") && strings.Contains(line, key) {
			return true
		}
	}
	return false
}

// fullMasterConfig uses every field master reads (storageStruct.go).
func fullMasterConfig(t *testing.T) Config {
	cfg := newConfig(t)
	srv := cfg.Server()
	srv["debug"] = true
	srv["log_level"] = "info"
	srv["http_demo"] = true
	srv["http_debug"] = false
	srv["http_login"] = "admin"
	srv["http_password"] = "s3cret"
	srv["http_auth"] = false
	srv["http_dir"] = filepath.Join(repoRoot, "web")
	srv["rtsp_port"] = fmt.Sprintf("127.0.0.1:%d", freePort(t))
	srv["https"] = false
	srv["https_port"] = fmt.Sprintf("127.0.0.1:%d", freePort(t))
	srv["https_cert"] = "server.crt"
	srv["https_key"] = "server.key"
	srv["https_auto_tls"] = false
	srv["https_auto_tls_name"] = ""
	srv["ice_servers"] = []string{"stun:stun.example.org:3478"}
	srv["ice_username"] = "iceuser"
	srv["ice_credential"] = "icepass"
	srv["ice_candidates"] = []string{"127.0.0.1"}
	srv["token"] = map[string]any{"enable": false, "backend": "http://127.0.0.1:1/auth"}
	srv["webrtc_port_min"] = 50000
	srv["webrtc_port_max"] = 50100
	srv["defaults"] = map[string]any{"audio": true} // dead key in master's sample
	cfg["channel_defaults"] = map[string]any{"on_demand": true, "audio": true}
	cfg.AddStream("s1", "Stream one", map[string]map[string]any{
		"0": {"name": "main", "url": "rtsp://127.0.0.1:1/main", "on_demand": true, "debug": false, "insecure_skip_verify": true, "audio": true},
		"1": {"name": "sub", "url": "rtsps://127.0.0.1:1/sub"},
	})
	return cfg
}

var channelFields = []string{"name", "url", "on_demand", "debug", "insecure_skip_verify", "audio"}

// effective returns a channel field after channel_defaults, as both master
// (mergo at load) and the refactor (Normalize) apply them.
func effective(defaults, ch map[string]any, k string) any {
	if v, ok := ch[k]; ok && !isZero(v) {
		return v
	}
	if v, ok := defaults[k]; ok {
		return v
	}
	return nil
}

func isZero(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case bool:
		return !x
	case string:
		return x == ""
	case float64:
		return x == 0
	}
	return false
}

func normJSON(v any) any {
	b, _ := json.Marshal(v)
	var out any
	json.Unmarshal(b, &out)
	return out
}

// item02: every master config field is read; a save through the API writes
// an equivalent file (dead keys dropped in refactor).
func item02ConfigFields(t *testing.T) {
	t.Parallel()
	cfg := fullMasterConfig(t)
	in := normJSON(cfg).(map[string]any)
	s := startServer(t, cfg)

	r := s.API("GET", "/streams", nil)
	st, p, ok := r.Envelope()
	if r.Code != 200 || !ok || st != 1 {
		t.Fatalf("GET /streams: %d %s", r.Code, r.Body)
	}
	streams, _ := p.(map[string]any)
	s1, _ := streams["s1"].(map[string]any)
	if s1 == nil || s1["name"] != "Stream one" {
		t.Fatalf("stream s1 not served as configured: %s", r.Body)
	}
	chs, _ := s1["channels"].(map[string]any)
	if len(chs) != 2 {
		t.Fatalf("want 2 channels, got %s", r.Body)
	}

	// trigger a save
	add := s.API("POST", "/stream/s2/add", map[string]any{"name": "two", "channels": map[string]any{"0": map[string]any{"url": "rtsp://127.0.0.1:1/two", "on_demand": true}}})
	if add.Code != 200 {
		t.Fatalf("add: %d %s", add.Code, add.Body)
	}
	saved, raw := s.ReadConfig()
	t.Logf("saved config:\n%s", raw)

	inSrv := in["server"].(map[string]any)
	outSrv, _ := saved["server"].(map[string]any)
	if outSrv == nil {
		t.Fatal("saved config has no server section")
	}
	dead := map[string]bool{}
	for _, k := range deadServerKeys {
		dead[k] = true
	}
	for k, v := range inSrv {
		got, present := outSrv[k]
		switch {
		case k == "defaults":
			if present {
				t.Errorf("dead server.defaults written back")
			}
		case dead[k]:
			if present != deadKeysSaved {
				t.Errorf("server.%s present=%v after save, want %v (Table 6)", k, present, deadKeysSaved)
			}
			if present && k != "log_level" && !reflect.DeepEqual(normLevel(k, got), normLevel(k, v)) {
				t.Errorf("server.%s = %v, want %v", k, got, v)
			}
		default:
			if !present {
				t.Errorf("server.%s missing after save", k)
				continue
			}
			// A zero value inside a nested object (token.enable: false) may
			// be omitted on save: the file loads to the same config.
			if !reflect.DeepEqual(dropZero(normLevel(k, got)), dropZero(normLevel(k, v))) {
				t.Errorf("server.%s = %#v, want %#v", k, got, v)
			}
		}
	}
	inDef, _ := in["channel_defaults"].(map[string]any)
	outDef, _ := saved["channel_defaults"].(map[string]any)
	for k, v := range inDef {
		if !reflect.DeepEqual(outDef[k], v) {
			t.Errorf("channel_defaults.%s = %v, want %v", k, outDef[k], v)
		}
	}
	outStreams, _ := saved["streams"].(map[string]any)
	if _, ok := outStreams["s2"]; !ok {
		t.Errorf("added stream s2 not saved")
	}
	inS1 := in["streams"].(map[string]any)["s1"].(map[string]any)
	outS1, _ := outStreams["s1"].(map[string]any)
	if outS1 == nil || outS1["name"] != inS1["name"] {
		t.Fatalf("s1 not saved as loaded: %v", outS1)
	}
	inCh := inS1["channels"].(map[string]any)
	outCh, _ := outS1["channels"].(map[string]any)
	for id, c := range inCh {
		oc, _ := outCh[id].(map[string]any)
		if oc == nil {
			t.Errorf("channel %s not saved", id)
			continue
		}
		for _, f := range channelFields {
			want := effective(inDef, c.(map[string]any), f)
			got := effective(outDef, oc, f)
			if !reflect.DeepEqual(nz(want), nz(got)) {
				t.Errorf("channel %s.%s effective %v, want %v", id, f, got, want)
			}
		}
		if _, ok := oc["status"]; ok {
			t.Errorf("runtime status written to config for channel %s", id)
		}
	}
}

// normLevel lets log_level be either the name or logrus' number.
func normLevel(k string, v any) any {
	if k != "log_level" {
		return v
	}
	names := map[float64]string{0: "panic", 1: "fatal", 2: "error", 3: "warning", 4: "info", 5: "debug", 6: "trace"}
	if f, ok := v.(float64); ok {
		return names[f]
	}
	if s, ok := v.(string); ok && s == "warn" {
		return "warning"
	}
	return v
}

// dropZero removes zero-valued keys from a JSON object (one level).
func dropZero(v any) any {
	m, ok := v.(map[string]any)
	if !ok {
		return v
	}
	out := map[string]any{}
	for k, x := range m {
		if !isZero(x) {
			out[k] = x
		}
	}
	return out
}

func nz(v any) any {
	if isZero(v) {
		return nil
	}
	return v
}

// issue473/367: a camera URL with ? and & passes the API, is saved and read
// back unchanged.
func issue473URLQuery(t *testing.T) {
	t.Parallel()
	const camURL = "rtsp://admin:pa55@127.0.0.1:1/cam/realmonitor?channel=1&subtype=0&x=<y>"
	masked := strings.Replace(camURL, ":pa55@", ":***@", 1)
	wantAPI := pick(camURL, masked)

	cfg := newConfig(t)
	s := startServer(t, cfg)
	r := s.API("POST", "/stream/q/add", map[string]any{"name": "query", "channels": map[string]any{"0": map[string]any{"url": camURL, "on_demand": true}}})
	if r.Code != 200 {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	checkInfo := func(s *Server, when string) {
		t.Helper()
		r := s.API("GET", "/stream/q/channel/0/info", nil)
		_, p, ok := r.Envelope()
		if r.Code != 200 || !ok {
			t.Fatalf("%s info: %d %s", when, r.Code, r.Body)
		}
		if u, _ := p.(map[string]any)["url"].(string); u != wantAPI {
			t.Errorf("%s: info url %q, want %q (Table 4)", when, u, wantAPI)
		}
		if esc := strings.Contains(string(r.Body), escapedAmp); esc != jsonHTMLEscaped {
			t.Errorf("%s: API body HTML-escaped=%v, want %v (Table 3): %s", when, esc, jsonHTMLEscaped, r.Body)
		}
		rs := s.API("GET", "/streams", nil)
		if !strings.Contains(decodeJSONString(rs.Body), wantAPI) {
			t.Errorf("%s: /streams does not carry the URL %q: %s", when, wantAPI, rs.Body)
		}
	}
	checkInfo(s, "after add")

	saved, raw := s.ReadConfig()
	u := saved["streams"].(map[string]any)["q"].(map[string]any)["channels"].(map[string]any)["0"].(map[string]any)["url"]
	if u != camURL {
		t.Errorf("saved url %q, want %q (password kept in file)", u, camURL)
	}
	if esc := strings.Contains(string(raw), escapedAmp); esc != jsonHTMLEscaped {
		t.Errorf("config file HTML-escaped=%v, want %v (Table 3)", esc, jsonHTMLEscaped)
	}

	// restart on the saved file and read again
	s.Stop()
	s2 := startServerOpts(t, nil, serverOpts{configPath: s.ConfigPath, dir: s.Dir, noWait: true})
	s2.Addr, s2.Base, s2.auth = s.Addr, s.Base, s.auth
	s2.waitReady()
	checkInfo(s2, "after restart")

	t.Run("masked_password_kept_on_edit", func(t *testing.T) {
		skipUnless(t, passwordMasked, "Table 4 passwordMasked")
		r := s2.API("POST", "/stream/q/channel/0/edit", map[string]any{"url": masked, "on_demand": true})
		if r.Code != 200 {
			t.Fatalf("edit: %d %s", r.Code, r.Body)
		}
		saved, _ := s2.ReadConfig()
		u := saved["streams"].(map[string]any)["q"].(map[string]any)["channels"].(map[string]any)["0"].(map[string]any)["url"]
		if u != camURL {
			t.Errorf("after edit with *** saved url %q, want %q", u, camURL)
		}
	})
}

// escapedAmp is the JSON HTML escape of '&' (backslash, u, 0026).
var escapedAmp = string([]byte{0x5c}) + "u0026"

// decodeJSONString undoes &-style escapes so substring checks work in
// both modes.
func decodeJSONString(b []byte) string {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return string(b)
	}
	out, _ := json.Marshal(v)
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	enc.Encode(v)
	_ = out
	return sb.String()
}

// issue398: the config is written to the -config path, not to ./config.json.
func issue398ConfigPath(t *testing.T) {
	t.Parallel()
	cfg := newConfig(t)
	cwd := t.TempDir()
	p := filepath.Join(t.TempDir(), "conf.d", "rtsp.json")
	s := startServerOpts(t, cfg, serverOpts{dir: cwd, configPath: p})
	before, _ := os.ReadFile(p)
	r := s.API("POST", "/stream/new398/add", map[string]any{"name": "n", "channels": map[string]any{"0": map[string]any{"url": "rtsp://127.0.0.1:1/x", "on_demand": true}}})
	if r.Code != 200 {
		t.Fatalf("add: %d %s", r.Code, r.Body)
	}
	after, _ := os.ReadFile(p)
	if string(before) == string(after) || !strings.Contains(string(after), "new398") {
		t.Errorf("config at -config path not updated:\n%s", after)
	}
	if _, err := os.Stat(filepath.Join(cwd, "config.json")); err == nil {
		t.Errorf("config.json written to the working directory")
	}
}
