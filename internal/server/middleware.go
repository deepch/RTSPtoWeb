package server

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

// The proto values master sent to the token backend.
const (
	ProtoHLS    = "HLS"
	ProtoMSE    = "WS"
	ProtoWebRTC = "WebRTC"
	ProtoSave   = "save"
)

// basicAuth closes h when http_login and http_password are both set, as
// gin.BasicAuth did in master.
func (s *Server) basicAuth(h http.Handler) http.Handler {
	login, password := s.opts.Config.Server.HTTPLogin, s.opts.Config.Server.HTTPPassword
	if login == "" || password == "" {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || !equal(u, login) || !equal(p, password) {
			w.Header().Set("WWW-Authenticate", `Basic realm="Authorization Required"`)
			writeJSON(w, http.StatusUnauthorized, message{Status: 0, Payload: errNotAuthenticate.Error()})
			return
		}
		h.ServeHTTP(w, r)
	})
}

// equal compares in constant time, also for strings of different length.
func equal(a, b string) bool {
	ha, hb := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(ha[:], hb[:]) == 1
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
func (s *Server) tokenAuth(proto string, h http.Handler) http.Handler {
	t := s.opts.Config.Server.Token
	if !t.Enable {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.URL.Query().Get("token")
		if err := s.askToken(r, t.Backend, tokenRequest{
			Proto:   proto,
			Stream:  r.PathValue("uuid"),
			Channel: r.PathValue("channel"),
			Token:   token,
			IP:      clientIP(r),
		}); err != nil {
			code := http.StatusForbidden
			if token == "" {
				code = http.StatusUnauthorized
			}
			slog.Info("http: token refused", "proto", proto, "path", r.URL.Path, "err", err)
			writeJSON(w, code, message{Status: 0, Payload: errUnauthorized.Error()})
			return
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

// clientIP is the ip sent to the token backend, found as gin's ClientIP
// found it in master (all proxies trusted): the first address of
// X-Forwarded-For, then X-Real-IP, then the peer address.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := net.ParseIP(strings.TrimSpace(first)); ip != nil {
			return ip.String()
		}
	}
	if ip := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); ip != nil {
		return ip.String()
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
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
			writeJSON(w, http.StatusInternalServerError, message{Status: 0, Payload: "internal error"})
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
