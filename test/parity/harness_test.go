//go:build parity

package parity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var (
	binPath  string // server binary under test
	repoRoot string // repository root (../.. from this module)
	tmpRoot  string // temp dir for the whole run
)

func TestMain(m *testing.M) {
	os.Exit(runMain(m))
}

func runMain(m *testing.M) int {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	repoRoot = filepath.Clean(filepath.Join(wd, "..", ".."))
	if r := os.Getenv("PARITY_REPO"); r != "" {
		repoRoot = r
	}
	tmpRoot, err = os.MkdirTemp("", "rtsptoweb-parity-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer os.RemoveAll(tmpRoot)

	binPath = os.Getenv("PARITY_BIN")
	if binPath == "" {
		binPath = filepath.Join(tmpRoot, "rtsp-to-web")
		pkg := "./cmd/rtsptoweb"
		if _, err := os.Stat(filepath.Join(repoRoot, pkg)); os.IsNotExist(err) {
			pkg = "." // Older master checkouts.
		}
		cmd := exec.Command("go", "build", "-o", binPath, pkg)
		cmd.Dir = repoRoot
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(os.Stderr, "parity: build %s: %v\n", repoRoot, err)
			return 1
		}
	}
	fmt.Fprintf(os.Stderr, "parity: mode=%s bin=%s repo=%s\n", mode, binPath, repoRoot)
	code := m.Run()
	stopSharedSources()
	return code
}

// ---------------------------------------------------------------------------
// ports
// ---------------------------------------------------------------------------

var portMu sync.Mutex
var usedPorts = map[int]bool{}

// freePort returns a TCP port on 127.0.0.1 that nobody listens on and that
// this run has not handed out before.
func freePort(t testing.TB) int {
	t.Helper()
	portMu.Lock()
	defer portMu.Unlock()
	for i := 0; i < 100; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		p := l.Addr().(*net.TCPAddr).Port
		l.Close()
		if !usedPorts[p] {
			usedPorts[p] = true
			return p
		}
	}
	t.Fatal("no free port")
	return 0
}

// freeUDPRange returns n consecutive free UDP ports.
func freeUDPRange(t testing.TB, n int) (int, int) {
	t.Helper()
	portMu.Lock()
	defer portMu.Unlock()
	for base := 41000 + int(time.Now().UnixNano()%4000)*4; base < 64000; base += n {
		ok := true
		for p := base; p < base+n; p++ {
			if usedPorts[p] {
				ok = false
				break
			}
			c, err := net.ListenUDP("udp", &net.UDPAddr{Port: p})
			if err != nil {
				ok = false
				break
			}
			c.Close()
		}
		if ok {
			for p := base; p < base+n; p++ {
				usedPorts[p] = true
			}
			return base, base + n - 1
		}
	}
	t.Fatal("no free UDP range")
	return 0, 0
}

// ---------------------------------------------------------------------------
// config
// ---------------------------------------------------------------------------

// Config is the JSON config file as a tree; tests edit it freely.
type Config map[string]any

func (c Config) Server() map[string]any { return c["server"].(map[string]any) }

func (c Config) Streams() map[string]any {
	if c["streams"] == nil {
		c["streams"] = map[string]any{}
	}
	return c["streams"].(map[string]any)
}

// AddStream adds a stream with the given channels (channel id → fields).
func (c Config) AddStream(id, name string, channels map[string]map[string]any) {
	ch := map[string]any{}
	for k, v := range channels {
		ch[k] = v
	}
	c.Streams()[id] = map[string]any{"name": name, "channels": ch}
}

// newConfig returns a minimal config with fresh ports. In master mode it
// also points http_dir at the repository web/ (master reads templates from
// disk; the refactor embeds them and would only warn about the key) and turns
// logs on (master discards all logs unless debug is true).
func newConfig(t testing.TB) Config {
	t.Helper()
	srv := map[string]any{
		"http_demo":     true,
		"http_login":    "",
		"http_password": "",
		"http_auth":     false,
		"http_port":     fmt.Sprintf("127.0.0.1:%d", freePort(t)),
		"https":         false,
		"ice_servers":   []string{},
		"log_level":     "debug",
	}
	if isMaster() {
		srv["debug"] = true
		srv["http_dir"] = filepath.Join(repoRoot, "web")
		srv["rtsp_port"] = fmt.Sprintf("127.0.0.1:%d", freePort(t))
	}
	return Config{"server": srv, "streams": map[string]any{}}
}

// ---------------------------------------------------------------------------
// server process
// ---------------------------------------------------------------------------

// Server is one running RTSPtoWeb process.
type Server struct {
	t          testing.TB
	Dir        string // working directory of the process (save/ lands here)
	ConfigPath string
	Addr       string // host:port of HTTP
	Base       string // http://host:port
	cmd        *exec.Cmd
	logs       *syncBuffer
	done       chan struct{}
	exitErr    error
	auth       []string // Authorization header for the management API, if any
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type serverOpts struct {
	configPath string   // explicit path for the config file
	dir        string   // explicit working dir
	extraArgs  []string // more command line args
	noWait     bool     // do not wait for HTTP readiness
}

func writeConfig(t testing.TB, path string, cfg Config) {
	t.Helper()
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

func startServer(t testing.TB, cfg Config) *Server {
	return startServerOpts(t, cfg, serverOpts{})
}

func startServerOpts(t testing.TB, cfg Config, o serverOpts) *Server {
	t.Helper()
	dir := o.dir
	if dir == "" {
		dir = t.TempDir()
	}
	cfgPath := o.configPath
	if cfgPath == "" {
		cfgPath = filepath.Join(dir, "config.json")
	}
	if cfg != nil {
		writeConfig(t, cfgPath, cfg)
	}
	s := &Server{t: t, Dir: dir, ConfigPath: cfgPath, logs: &syncBuffer{}, done: make(chan struct{})}
	if cfg != nil {
		s.Addr = cfg.Server()["http_port"].(string)
		s.Base = "http://" + s.Addr
		srv := cfg.Server()
		if l, _ := srv["http_login"].(string); l != "" {
			if p, _ := srv["http_password"].(string); p != "" {
				s.auth = []string{"Authorization", basicAuth(l, p)}
			}
		}
	}
	args := append([]string{"-config", cfgPath}, o.extraArgs...)
	s.cmd = exec.Command(binPath, args...)
	s.cmd.Dir = dir
	s.cmd.Stdout = s.logs
	s.cmd.Stderr = s.logs
	s.cmd.Env = append(os.Environ(), "GIN_MODE=release")
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		s.exitErr = s.cmd.Wait()
		close(s.done)
	}()
	t.Cleanup(func() {
		s.Stop()
		if t.Failed() || os.Getenv("PARITY_LOGS") != "" {
			t.Logf("server logs (%s):\n%s", s.Addr, tail(s.logs.String(), 6000))
		}
	})
	if !o.noWait {
		s.waitReady()
	}
	return s
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "...\n" + s[len(s)-n:]
}

func (s *Server) waitReady() {
	s.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-s.done:
			s.t.Fatalf("server exited before ready: %v\n%s", s.exitErr, tail(s.logs.String(), 4000))
		default:
		}
		c, err := net.DialTimeout("tcp", s.Addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	s.t.Fatalf("server not ready on %s\n%s", s.Addr, tail(s.logs.String(), 4000))
}

// Stop sends SIGTERM and waits; kills after 8 s.
func (s *Server) Stop() {
	select {
	case <-s.done:
		return
	default:
	}
	_ = s.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-s.done:
	case <-time.After(8 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done
	}
}

// WaitExit waits for the process to exit by itself and returns its code.
func (s *Server) WaitExit(d time.Duration) (int, bool) {
	select {
	case <-s.done:
		var ee *exec.ExitError
		if errors.As(s.exitErr, &ee) {
			return ee.ExitCode(), true
		}
		if s.exitErr == nil {
			return 0, true
		}
		return -1, true
	case <-time.After(d):
		return 0, false
	}
}

func (s *Server) Logs() string { return s.logs.String() }

// ReadConfig reads the config file back as a tree.
func (s *Server) ReadConfig() (map[string]any, []byte) {
	s.t.Helper()
	b, err := os.ReadFile(s.ConfigPath)
	if err != nil {
		s.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		s.t.Fatalf("config not JSON: %v\n%s", err, b)
	}
	return m, b
}

// ---------------------------------------------------------------------------
// HTTP helpers
// ---------------------------------------------------------------------------

var httpc = &http.Client{
	Timeout: 60 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Resp is a buffered HTTP response.
type Resp struct {
	Code   int
	Header http.Header
	Body   []byte
	Dur    time.Duration
}

// Envelope decodes {status, payload}; ok=false if the body is not one.
func (r Resp) Envelope() (status int, payload any, ok bool) {
	var m map[string]json.RawMessage
	if json.Unmarshal(r.Body, &m) != nil {
		return 0, nil, false
	}
	st, ok1 := m["status"]
	pl, ok2 := m["payload"]
	if !ok1 || !ok2 {
		return 0, nil, false
	}
	if json.Unmarshal(st, &status) != nil {
		return 0, nil, false
	}
	_ = json.Unmarshal(pl, &payload)
	return status, payload, true
}

func (s *Server) Do(method, path string, body any, hdr ...string) Resp {
	s.t.Helper()
	return doReq(s.t, method, s.Base+path, body, hdr...)
}

func doReq(t testing.TB, method, url string, body any, hdr ...string) Resp {
	t.Helper()
	var rd io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
		ctype = "application/json"
	case []byte:
		rd = bytes.NewReader(b)
		ctype = "application/json"
	default:
		j, err := json.Marshal(b)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(j)
		ctype = "application/json"
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	start := time.Now()
	res, err := httpc.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return Resp{Code: res.StatusCode, Header: res.Header, Body: b, Dur: time.Since(start)}
}

// eventually polls f until it returns true or d passes.
func eventually(d time.Duration, f func() bool) bool {
	deadline := time.Now().Add(d)
	for {
		if f() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(250 * time.Millisecond)
	}
}

// channelOnline reports the channel status from .../info (status 1 = online).
func (s *Server) channelOnline(id, ch string) bool {
	r := doReqNoFatal(s.Base+"/stream/"+id+"/channel/"+ch+"/info", s.authHeader()...)
	if r.Code != 200 {
		return false
	}
	_, p, ok := r.Envelope()
	if !ok {
		return false
	}
	m, _ := p.(map[string]any)
	st, _ := m["status"].(float64)
	return st == 1
}

func (s *Server) authHeader() []string { return s.auth }

// API is Do with the configured basic auth.
func (s *Server) API(method, path string, body any) Resp {
	s.t.Helper()
	return doReq(s.t, method, s.Base+path, body, s.auth...)
}

func doReqNoFatal(url string, hdr ...string) Resp {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return Resp{}
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	res, err := httpc.Do(req.WithContext(ctx))
	if err != nil {
		return Resp{}
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return Resp{Code: res.StatusCode, Header: res.Header, Body: b}
}

func basicAuth(u, p string) string {
	return "Basic " + b64([]byte(u+":"+p))
}

// requireTool skips when an external tool is missing.
func requireTool(t testing.TB, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s not found in PATH", name)
	}
	return p
}

func goos() string { return runtime.GOOS }
