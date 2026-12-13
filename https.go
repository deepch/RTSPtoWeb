package main

// The HTTPS listener of master (apiHTTPRouter.go at ce4559e): when "https"
// is on, the same handler is served over TLS on https_port next to the HTTP
// port, with the certificate from https_cert/https_key or, with
// https_auto_tls, from Let's Encrypt for https_auto_tls_name. Master used
// gin RunTLS and github.com/gin-gonic/autotls; here it is net/http and
// golang.org/x/crypto/acme/autocert, the package autotls is built on, with
// its host whitelist and its default cache directory (autocert.NewListener).
// The server is started and shut down like the HTTP server of RTSPtoWebRTC
// main.go (github.com/deepch/RTSPtoWebRTC 46e6452).

import (
	"crypto/tls"
	"errors"
	"fmt"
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

// newHTTPSServer returns the HTTPS server for s, or nil when "https" is
// off. Start it with ListenAndServeTLS("", ""): the certificate is in its
// TLSConfig.
func newHTTPSServer(s config.Server, h http.Handler) (*http.Server, error) {
	if !s.HTTPS {
		return nil, nil
	}
	addr := defaultHTTPSAddr
	if p := strings.TrimSpace(s.HTTPSPort); p != "" {
		addr = config.NormalizeAddr(p)
	}
	var tlsConfig *tls.Config
	if s.HTTPSAutoTLS {
		name := strings.TrimSpace(s.HTTPSAutoTLSName)
		if name == "" {
			return nil, errors.New("https_auto_tls needs https_auto_tls_name, the domain to get a certificate for")
		}
		m := &autocert.Manager{
			Prompt:     autocert.AcceptTOS,
			HostPolicy: autocert.HostWhitelist(name),
			Cache:      autocert.DirCache(autocertCacheDir()),
		}
		// Answers the tls-alpn-01 challenge on this listener.
		tlsConfig = m.TLSConfig()
	} else {
		if s.HTTPSCert == "" || s.HTTPSKey == "" {
			return nil, errors.New("https needs https_cert and https_key, or https_auto_tls")
		}
		cert, err := tls.LoadX509KeyPair(s.HTTPSCert, s.HTTPSKey)
		if err != nil {
			return nil, fmt.Errorf("https: %w", err)
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}}
	}
	return &http.Server{Addr: addr, Handler: h, TLSConfig: tlsConfig, ReadHeaderTimeout: 10 * time.Second}, nil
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
