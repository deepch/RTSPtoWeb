package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// selfSigned writes a certificate for 127.0.0.1 and its key to dir and
// returns their paths and a pool that trusts the certificate.
func selfSigned(t *testing.T, dir string) (certFile, keyFile string, pool *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "rtsptoweb test"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IsCA:                  true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile = filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key")
	os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
	os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600)
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool = x509.NewCertPool()
	pool.AddCert(cert)
	return certFile, keyFile, pool
}

func writeConfig(t *testing.T, server map[string]any) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"server": server})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, data, 0o600)
	return path
}

func get(t *testing.T, c *http.Client, url string) (int, string) {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// TestRunHTTPS: with "https" on, the same API is served over TLS on
// https_port while HTTP keeps working on http_port, and both stop with run.
func TestRunHTTPS(t *testing.T) {
	certFile, keyFile, pool := selfSigned(t, t.TempDir())
	httpAddr, httpsAddr := freeAddr(t), freeAddr(t)
	path := writeConfig(t, map[string]any{
		"http_port": httpAddr, "https": true, "https_port": httpsAddr,
		"https_cert": certFile, "https_key": keyFile,
	})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- run(ctx, []string{"-config", path}, io.Discard) }()
	waitListening(t, httpAddr)
	waitListening(t, httpsAddr)

	tlsClient := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}}
	plain := &http.Client{Transport: &http.Transport{}}

	// A stream added over HTTPS is seen over HTTP: one handler, one registry.
	body := `{"name":"cam","channels":{"0":{"url":"rtsp://127.0.0.1:1/a","on_demand":true}}}`
	resp, err := tlsClient.Post("https://"+httpsAddr+"/stream/cam/add", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if resp.TLS == nil {
		t.Error("response not over TLS")
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("add over https: %d", resp.StatusCode)
	}
	codeHTTP, bodyHTTP := get(t, plain, "http://"+httpAddr+"/streams")
	codeHTTPS, bodyHTTPS := get(t, tlsClient, "https://"+httpsAddr+"/streams")
	if codeHTTP != http.StatusOK || codeHTTPS != http.StatusOK || bodyHTTP != bodyHTTPS || !strings.Contains(bodyHTTP, `"cam"`) {
		t.Errorf("http %d %s\nhttps %d %s", codeHTTP, bodyHTTP, codeHTTPS, bodyHTTPS)
	}

	// Plain HTTP on the TLS port is refused, as by gin RunTLS in master.
	if code, _ := get(t, plain, "http://"+httpsAddr+"/streams"); code != http.StatusBadRequest {
		t.Errorf("plain http on https_port: %d", code)
	}

	// A connection the client dialed but sent nothing on is "new" for the
	// server, and Shutdown waits up to 5 s for it; close them first.
	tlsClient.CloseIdleConnections()
	plain.CloseIdleConnections()
	cancel()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatalf("run = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop")
	}
	for _, addr := range []string{httpAddr, httpsAddr} {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			t.Errorf("%s still listening after shutdown", addr)
		}
	}
}

// A broken HTTPS setup stops run before anything listens, as master exited
// when RunTLS failed.
func TestRunHTTPSErrors(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile, _ := selfSigned(t, dir)
	for name, server := range map[string]map[string]any{
		"no cert":           {"https": true},
		"missing file":      {"https": true, "https_cert": filepath.Join(dir, "nope.crt"), "https_key": keyFile},
		"key is cert":       {"https": true, "https_cert": certFile, "https_key": certFile},
		"auto tls, no name": {"https": true, "https_auto_tls": true},
	} {
		httpAddr := freeAddr(t)
		server["http_port"] = httpAddr
		server["https_port"] = freeAddr(t)
		if err := run(context.Background(), []string{"-config", writeConfig(t, server)}, io.Discard); err == nil {
			t.Errorf("%s: no error", name)
		}
		if c, err := net.Dial("tcp", httpAddr); err == nil {
			c.Close()
			t.Errorf("%s: http left listening", name)
		}
	}
}

// When the HTTPS port is busy run returns the error and shuts HTTP down.
func TestRunHTTPSPortInUse(t *testing.T) {
	certFile, keyFile, _ := selfSigned(t, t.TempDir())
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	httpAddr := freeAddr(t)
	path := writeConfig(t, map[string]any{
		"http_port": httpAddr, "https": true, "https_port": ln.Addr().String(),
		"https_cert": certFile, "https_key": keyFile,
	})
	errc := make(chan error, 1)
	go func() { errc <- run(context.Background(), []string{"-config", path}, io.Discard) }()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("busy https port accepted")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not return")
	}
	if c, err := net.Dial("tcp", httpAddr); err == nil {
		c.Close()
		t.Error("http left listening")
	}
}

func TestNewHTTPSServer(t *testing.T) {
	if srv, m, err := newHTTPSServer(config.Server{HTTPSCert: "x", HTTPSKey: "y"}, http.NotFoundHandler()); srv != nil || m != nil || err != nil {
		t.Errorf("https off: %v, %v, %v", srv, m, err)
	}
	certFile, keyFile, _ := selfSigned(t, t.TempDir())
	for port, want := range map[string]string{"": ":443", " 8443 ": ":8443", "127.0.0.1:8443": "127.0.0.1:8443"} {
		srv, m, err := newHTTPSServer(config.Server{HTTPS: true, HTTPSPort: port, HTTPSCert: certFile, HTTPSKey: keyFile}, http.NotFoundHandler())
		if err != nil || m != nil || srv.Addr != want || len(srv.TLSConfig.Certificates) != 1 {
			t.Errorf("https_port %q: %v, %v", port, srv, err)
		}
	}

	// autocert: the certificate is asked for https_auto_tls_name only, and
	// the tls-alpn-01 challenge is answered on this listener.
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	srv, m, err := newHTTPSServer(config.Server{HTTPS: true, HTTPSAutoTLS: true, HTTPSAutoTLSName: "cam.example.com"}, http.NotFoundHandler())
	if err != nil || m == nil {
		t.Fatal(m, err)
	}
	if srv.Addr != ":443" || srv.TLSConfig.GetCertificate == nil || !slices.Contains(srv.TLSConfig.NextProtos, "acme-tls/1") {
		t.Errorf("auto tls: addr %q, next protos %v", srv.Addr, srv.TLSConfig.NextProtos)
	}
	_, err = srv.TLSConfig.GetCertificate(&tls.ClientHelloInfo{ServerName: "other.example.com"})
	if err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Errorf("certificate for a host not in https_auto_tls_name: %v", err)
	}
}

func TestAutocertCacheDir(t *testing.T) {
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Skip(err)
	}
	if got, want := autocertCacheDir(), filepath.Join(cache, "golang-autocert"); got != want {
		t.Errorf("cache dir = %q, want %q", got, want)
	}
}

// The HTTPS keys of master are read and saved back under the same names.
func TestHTTPSConfigRoundTrip(t *testing.T) {
	const in = `{"server": {"https": true, "https_port": ":8443", "https_cert": "server.crt", "https_key": "server.key",
		"https_auto_tls": true, "https_auto_tls_name": "cam.example.com"}}`
	cfg, _, err := config.Parse([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	want := config.Server{HTTPS: true, HTTPSPort: ":8443", HTTPSCert: "server.crt", HTTPSKey: "server.key", HTTPSAutoTLS: true, HTTPSAutoTLSName: "cam.example.com"}
	got := config.Server{HTTPS: cfg.Server.HTTPS, HTTPSPort: cfg.Server.HTTPSPort, HTTPSCert: cfg.Server.HTTPSCert,
		HTTPSKey: cfg.Server.HTTPSKey, HTTPSAutoTLS: cfg.Server.HTTPSAutoTLS, HTTPSAutoTLSName: cfg.Server.HTTPSAutoTLSName}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parsed %+v", got)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	var raw struct{ Server map[string]any }
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	wantRaw := map[string]any{"https": true, "https_port": ":8443", "https_cert": "server.crt", "https_key": "server.key",
		"https_auto_tls": true, "https_auto_tls_name": "cam.example.com"}
	for k, v := range wantRaw {
		if !reflect.DeepEqual(raw.Server[k], v) {
			t.Errorf("saved %s = %v, want %v", k, raw.Server[k], v)
		}
	}
	again, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(again.Server, cfg.Server) {
		t.Errorf("after save and load: %+v, want %+v", again.Server, cfg.Server)
	}
}

func TestSamePort(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{":80", ":80", true},
		{"127.0.0.1:80", ":80", true},
		{":http", ":80", true},
		{":8083", ":80", false},
		{"8083", ":80", false},
	} {
		if got := samePort(c.a, c.b); got != c.want {
			t.Errorf("samePort(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

// startAutoTLS runs with https_auto_tls on and acmeHTTPAddr set to port80;
// it returns a stop function that checks run's result.
func startAutoTLS(t *testing.T, httpAddr, httpsAddr, port80 string) func() {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	old := acmeHTTPAddr
	acmeHTTPAddr = port80
	t.Cleanup(func() { acmeHTTPAddr = old })
	path := writeConfig(t, map[string]any{
		"http_port": httpAddr, "https": true, "https_port": httpsAddr,
		"https_auto_tls": true, "https_auto_tls_name": "cam.example.com",
	})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- run(ctx, []string{"-config", path}, io.Discard) }()
	waitListening(t, httpAddr)
	waitListening(t, httpsAddr)
	return func() {
		t.Helper()
		// See TestRunHTTPS: no spare client connections at Shutdown.
		noRedirect.CloseIdleConnections()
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
}

// challenge asks addr for an unknown http-01 token of cam.example.com;
// autocert answers 404 with its own message.
func challenge(t *testing.T, addr string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/.well-known/acme-challenge/unknown", nil)
	req.Host = "cam.example.com"
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

var noRedirect = &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// With https_auto_tls, port 80 answers the http-01 challenge and redirects
// everything else to HTTPS, as gin-gonic/autotls did in master.
func TestRunAutoTLSPort80(t *testing.T) {
	httpAddr, httpsAddr, port80 := freeAddr(t), freeAddr(t), freeAddr(t)
	stop := startAutoTLS(t, httpAddr, httpsAddr, port80)
	waitListening(t, port80)

	resp, err := noRedirect.Get("http://" + port80 + "/streams?x=1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	_, httpsPort, _ := net.SplitHostPort(httpsAddr)
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusFound || loc != "https://cam.example.com:"+httpsPort+"/streams?x=1" {
		t.Errorf("port 80: %d, Location %q", resp.StatusCode, loc)
	}
	if code, body := challenge(t, port80); code != http.StatusNotFound || !strings.Contains(body, "acme/autocert") {
		t.Errorf("http-01 on port 80: %d %q", code, body)
	}
	if code, _ := get(t, noRedirect, "http://"+httpAddr+"/streams"); code != http.StatusOK {
		t.Errorf("http_port: %d", code)
	}

	stop()
	if c, err := net.Dial("tcp", port80); err == nil {
		c.Close()
		t.Error("port 80 listener still open after shutdown")
	}
}

// When http_port is port 80, no second listener is opened: the HTTP handler
// is wrapped, so the API keeps working there without a redirect and the
// http-01 challenge is answered too.
func TestRunAutoTLSHTTPPortIs80(t *testing.T) {
	httpAddr := freeAddr(t)
	stop := startAutoTLS(t, httpAddr, freeAddr(t), httpAddr)
	defer stop()
	if code, body := get(t, noRedirect, "http://"+httpAddr+"/streams"); code != http.StatusOK || !strings.Contains(body, `"status"`) {
		t.Errorf("api on http_port: %d %q", code, body)
	}
	if code, body := challenge(t, httpAddr); code != http.StatusNotFound || !strings.Contains(body, "acme/autocert") {
		t.Errorf("http-01 on http_port: %d %q", code, body)
	}
}

// A busy or forbidden port 80 only warns: tls-alpn-01 on https_port still
// works, so run starts and serves HTTP.
func TestRunAutoTLSPort80Busy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	httpAddr := freeAddr(t)
	stop := startAutoTLS(t, httpAddr, freeAddr(t), ln.Addr().String())
	defer stop()
	if code, _ := get(t, noRedirect, "http://"+httpAddr+"/streams"); code != http.StatusOK {
		t.Errorf("http_port: %d", code)
	}
}

// The redirect goes to https_auto_tls_name on https_port, not to the
// request host on 443.
func TestHTTPSRedirect(t *testing.T) {
	for _, c := range []struct{ addr, want string }{
		{":443", "https://cam.example.com/a/b?x=1&y=2"},
		{":https", "https://cam.example.com/a/b?x=1&y=2"},
		{":8443", "https://cam.example.com:8443/a/b?x=1&y=2"},
		{"0.0.0.0:8443", "https://cam.example.com:8443/a/b?x=1&y=2"},
	} {
		h := httpsRedirect(" cam.example.com ", c.addr)
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, "http://10.0.0.5/a/b?x=1&y=2", nil))
			if loc := w.Header().Get("Location"); w.Code != http.StatusFound || loc != c.want {
				t.Errorf("%s %s: %d %q, want %q", c.addr, method, w.Code, loc, c.want)
			}
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "http://10.0.0.5/a", nil))
		if w.Code != http.StatusBadRequest || w.Header().Get("Location") != "" {
			t.Errorf("%s POST: %d %q", c.addr, w.Code, w.Header().Get("Location"))
		}
	}
}

// https_auto_tls on a port other than 443 warns: Let's Encrypt checks
// tls-alpn-01 on 443 only.
func TestAutoTLSPortWarning(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	old := slog.Default()
	defer slog.SetDefault(old)
	for port, warn := range map[string]bool{"": false, ":443": false, "0.0.0.0:443": false, ":8443": true} {
		var buf bytes.Buffer
		slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
		if _, _, err := newHTTPSServer(config.Server{HTTPS: true, HTTPSPort: port, HTTPSAutoTLS: true, HTTPSAutoTLSName: "cam.example.com"}, http.NotFoundHandler()); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(buf.String(), "port 443 only"); got != warn {
			t.Errorf("https_port %q: warning %v, want %v: %q", port, got, warn, buf.String())
		}
	}
}

// Both servers close idle keep-alive connections; no read or write
// timeout cuts MSE WebSockets or blocking HLS requests.
func TestServerTimeouts(t *testing.T) {
	certFile, keyFile, _ := selfSigned(t, t.TempDir())
	srv, _, err := newHTTPSServer(config.Server{HTTPS: true, HTTPSCert: certFile, HTTPSKey: keyFile}, http.NotFoundHandler())
	if err != nil {
		t.Fatal(err)
	}
	if srv.IdleTimeout != 120*time.Second || srv.ReadTimeout != 0 || srv.WriteTimeout != 0 {
		t.Errorf("https server timeouts: idle %v, read %v, write %v", srv.IdleTimeout, srv.ReadTimeout, srv.WriteTimeout)
	}
}
