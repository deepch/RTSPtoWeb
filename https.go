package main

// The HTTPS listener of master (apiHTTPRouter.go at ce4559e): when "https"
// is on, the same handler is served over TLS on https_port next to the HTTP
// port, with the certificate from https_cert/https_key or, with
// https_auto_tls, from Let's Encrypt for https_auto_tls_name. Master used
// gin RunTLS and github.com/gin-gonic/autotls; here it is net/http and
// golang.org/x/crypto/acme/autocert, the package autotls is built on, with
// its host whitelist and its default cache directory (autocert.NewListener).
// As autotls did, https_auto_tls also serves port 80: the http-01 challenge
// and a redirect to HTTPS (autocert.Manager.HTTPHandler); when http_port is
// port 80 itself, the HTTP handler is wrapped instead and keeps serving.
// The server is started and shut down like the HTTP server of RTSPtoWebRTC
// main.go (github.com/deepch/RTSPtoWebRTC 46e6452).

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// defaultHTTPSAddr is used when https_port is empty.
const defaultHTTPSAddr = ":443"

// acmeHTTPAddr is where https_auto_tls answers the http-01 challenge and
// redirects to HTTPS, as gin-gonic/autotls did on ":http". Tests change it.
var acmeHTTPAddr = ":80"

// newHTTPSServer returns the HTTPS server for s, or nil when "https" is
// off. Start it with ListenAndServeTLS("", ""): the certificate is in its
// TLSConfig. With https_auto_tls it also returns the autocert manager, for
// acmeHTTP.
func newHTTPSServer(s config.Server, h http.Handler) (*http.Server, *autocert.Manager, error) {
	if !s.HTTPS {
		return nil, nil, nil
	}
	addr := defaultHTTPSAddr
	if p := strings.TrimSpace(s.HTTPSPort); p != "" {
		addr = config.NormalizeAddr(p)
	}
	var tlsConfig *tls.Config
	var m *autocert.Manager
	if s.HTTPSAutoTLS {
		name := strings.TrimSpace(s.HTTPSAutoTLSName)
		if name == "" {
			return nil, nil, errors.New("https_auto_tls needs https_auto_tls_name, the domain to get a certificate for")
		}
		m = &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(name),
			Cache:      autocert.DirCache(autocertCacheDir()),
		}
		// Answers the tls-alpn-01 challenge on this listener.
		tlsConfig = m.TLSConfig()
	} else {
		if s.HTTPSCert == "" || s.HTTPSKey == "" {
			return nil, nil, errors.New("https needs https_cert and https_key, or https_auto_tls")
		}
		cert, err := tls.LoadX509KeyPair(s.HTTPSCert, s.HTTPSKey)
		if err != nil {
			return nil, nil, fmt.Errorf("https: %w", err)
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
	}
	return &http.Server{Addr: addr, Handler: h, TLSConfig: tlsConfig, ReadHeaderTimeout: 10 * time.Second}, m, nil
}

// acmeHTTP serves the http-01 challenge of m on port 80 (acmeHTTPAddr).
// When httpSrv listens on that port, its handler is wrapped, so the API and
// the UI keep working there without a redirect, and nil is returned.
// Otherwise a server with the challenge and a redirect to HTTPS is started
// and returned for shutdown. If port 80 is busy or not permitted, it warns
// and returns nil: tls-alpn-01 on https_port still gets the certificate.
func acmeHTTP(m *autocert.Manager, httpSrv *http.Server) *http.Server {
	if samePort(httpSrv.Addr, acmeHTTPAddr) {
		httpSrv.Handler = m.HTTPHandler(httpSrv.Handler)
		return nil
	}
	ln, err := net.Listen("tcp", acmeHTTPAddr)
	if err != nil {
		slog.Warn("https_auto_tls: no http-01 challenge and redirect to HTTPS, only tls-alpn-01 on https_port", "addr", acmeHTTPAddr, "err", err)
		return nil
	}
	srv := &http.Server{Addr: acmeHTTPAddr, Handler: m.HTTPHandler(nil), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("https_auto_tls: http-01 listener stopped", "addr", acmeHTTPAddr, "err", err)
		}
	}()
	slog.Info("listening for http-01 and redirect to https", "addr", acmeHTTPAddr)
	return srv
}

// samePort reports whether the listen addresses a and b use the same port.
func samePort(a, b string) bool {
	_, pa, errA := net.SplitHostPort(a)
	_, pb, errB := net.SplitHostPort(b)
	if errA != nil || errB != nil {
		return false
	}
	na, errA := net.LookupPort("tcp", pa)
	nb, errB := net.LookupPort("tcp", pb)
	return errA == nil && errB == nil && na == nb
}

// autocertCacheDir is the directory autocert.NewListener, and so master,
// keeps certificates in.
func autocertCacheDir() string {
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = "/.cache"
	}
	return filepath.Join(cache, "golang-autocert")
}
