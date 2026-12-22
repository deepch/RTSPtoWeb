package server

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// The proto values master sent to the token backend.
const (
	ProtoHLS    = "HLS"
	ProtoMSE    = "WS"
	ProtoWebRTC = "WebRTC"
	ProtoSave   = "save"
)

// basicAuth closes h when http_login and http_password are both set. Like
// gin.BasicAuth in master, it compares the Authorization header with the
// expected one in constant time.
func (s *Server) basicAuth(h http.Handler) http.Handler {
	login, password := s.opts.Config.Server.HTTPLogin, s.opts.Config.Server.HTTPPassword
	if login == "" || password == "" {
		return h
	}
	want := []byte("Basic " + base64.StdEncoding.EncodeToString([]byte(login+":"+password)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="Authorization Required"`)
			writeJSON(w, http.StatusUnauthorized, message{Status: 0, Payload: errNotAuthenticate.Error()})
			return
		}
		h.ServeHTTP(w, r)
	})
}

// tokenRequest and tokenResponse are the token backend protocol of master
// (streamRemoteAuthorization.go).
type tokenRequest struct {
	Proto   string `json:"proto,omitempty"`
	Stream  string `json:"stream,omitempty"`
	Channel string `json:"channel,omitempty"`
	Token   string `json:"token,omitempty"`
	IP      string `json:"ip,omitempty"`
}

type tokenResponse struct {
	Status string `json:"status,omitempty"`
}

// tokenAuth asks the token backend before h when token.enable is set. A
// refusal is 401 when the request had no ?token= and 403 when it had one,
// in the envelope; master answered 200 with an empty body (plan 1.4.1).
// A granted answer is reused for token.cache_ttl (tokencache.go).
func (s *Server) tokenAuth(proto string, h http.Handler) http.Handler {
	t := s.opts.Config.Server.Token
	if !t.Enable {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.URL.Query().Get("token")
		req := tokenRequest{
			Proto:   proto,
			Stream:  r.PathValue("uuid"),
			Channel: r.PathValue("channel"),
			Token:   token,
			IP:      clientIP(r, s.sec.proxies),
		}
		// An empty token is never cached: the backend may let anonymous
		// viewers in by address or time, and that answer must stay fresh.
		if token != "" && s.sec.tokens.granted(req) {
			h.ServeHTTP(w, r)
			return
		}
		if err := s.askToken(r, t.Backend, req); err != nil {
			code := http.StatusForbidden
			if token == "" {
				code = http.StatusUnauthorized
			}
			slog.Info("http: token refused", "proto", proto, "path", r.URL.Path, "err", err)
			writeJSON(w, code, message{Status: 0, Payload: errUnauthorized.Error()})
			return
		}
		if token != "" {
			s.sec.tokens.grant(req)
		}
		h.ServeHTTP(w, r)
	})
}

// askToken posts the request to the backend; nil means {"status":"1"}.
func (s *Server) askToken(r *http.Request, backend string, req tokenRequest) error {
	body, err := json.Marshal(req)
	if err != nil {
		return err
	}
	hr, err := http.NewRequestWithContext(r.Context(), http.MethodPost, backend, bytes.NewReader(body))
	if err != nil {
		return err
	}
	hr.Header.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := s.token.Do(hr)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var res tokenResponse
	if err := json.Unmarshal(data, &res); err != nil {
		return err
	}
	if res.Status != "1" {
		return fmt.Errorf("backend answered status %q", res.Status)
	}
	return nil
}

// security holds what the authorization middleware needs, built once by
// New from the server settings.
type security struct {
	proxies []netip.Prefix // trusted_proxies
	tokens  *tokenCache
}

func newSecurity(cfg config.Server) security {
	proxies, err := cfg.Proxies()
	if err != nil {
		// Normalize refuses such a config; a Config built in code that
		// skipped it trusts no proxy.
		slog.Error("http: trusted_proxies ignored, no proxy is trusted", "err", err)
		proxies = nil
	}
	return security{proxies: proxies, tokens: newTokenCache(cfg.Token.TTL(), tokenCacheSize)}
}

// clientIP is the ip sent to the token backend. X-Forwarded-For and
// X-Real-IP are believed only from a trusted proxy (trusted_proxies), so a
// viewer cannot forge them:
//
//   - a peer that is not a trusted proxy is the client, headers ignored;
//   - otherwise X-Forwarded-For is read from right to left, skipping
//     trusted proxies; the first untrusted address is the client, and the
//     leftmost one when all are trusted;
//   - a malformed entry stops the walk: everything to its right was a
//     trusted proxy, so no client was found and the peer address is used;
//   - X-Real-IP is read only when X-Forwarded-For is empty.
//
// Master took the first X-Forwarded-For address from anybody (gin
// ClientIP with all proxies trusted).
func clientIP(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	if !isTrusted(peer, trusted) {
		return peer.String()
	}
	if xff := strings.Join(r.Header.Values("X-Forwarded-For"), ","); strings.TrimSpace(xff) != "" {
		hops := strings.Split(xff, ",")
		var leftmost netip.Addr
		for i := len(hops) - 1; i >= 0; i-- {
			a, ok := parseHop(hops[i])
			if !ok {
				return peer.String()
			}
			if !isTrusted(a, trusted) {
				return a.String()
			}
			leftmost = a
		}
		return leftmost.String()
	}
	if a, ok := parseHop(r.Header.Get("X-Real-IP")); ok {
		return a.String()
	}
	return peer.String()
}

// parseHop parses one X-Forwarded-For entry: an IP, or an IP with a port
// as some proxies write it.
func parseHop(v string) (netip.Addr, bool) {
	v = strings.TrimSpace(v)
	if a, err := netip.ParseAddr(v); err == nil {
		return a.Unmap(), true
	}
	if ap, err := netip.ParseAddrPort(v); err == nil {
		return ap.Addr().Unmap(), true
	}
	return netip.Addr{}, false
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// recoverPanics turns a panic in a handler into a 500 in the envelope.
func recoverPanics(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			p := recover()
			if p == nil {
				return
			}
			if p == http.ErrAbortHandler {
				panic(p)
			}
			slog.Error("http: panic", "method", r.Method, "path", r.URL.Path, "panic", p)
			writeJSON(w, http.StatusInternalServerError, message{Status: 0, Payload: errInternal.Error()})
		}()
		h.ServeHTTP(w, r)
	})
}

// logRequests logs every request at debug level. The query is left out:
// it carries the viewer token.
func logRequests(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(rec, r)
		slog.Debug("http", "method", r.Method, "path", r.URL.Path, "status", rec.status,
			"duration", time.Since(start), "remote", r.RemoteAddr)
	})
}

// statusRecorder keeps the status code. Unwrap lets http.ResponseController
// reach Flush and Hijack of the real writer (MSE WebSocket, stage 4b).
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusRecorder) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status, w.wroteHeader = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusRecorder) Write(b []byte) (int, error) {
	w.wroteHeader = true
	return w.ResponseWriter.Write(b)
}

func (w *statusRecorder) Unwrap() http.ResponseWriter { return w.ResponseWriter }
