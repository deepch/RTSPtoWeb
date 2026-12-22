//go:build parity

package parity

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
)

// tokenBackend is the external authorization service: it records every
// request and allows tokens that start with "good".
type tokenBackend struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []tokenReq
}

type tokenReq struct {
	Method, ContentType string
	Raw                 string
	Proto               string `json:"proto"`
	Stream              string `json:"stream"`
	Channel             string `json:"channel"`
	Token               string `json:"token"`
	IP                  string `json:"ip"`
}

func newTokenBackend(t *testing.T) *tokenBackend {
	b := &tokenBackend{}
	b.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var q tokenReq
		_ = json.Unmarshal(raw, &q)
		q.Method, q.ContentType, q.Raw = r.Method, r.Header.Get("Content-Type"), string(raw)
		b.mu.Lock()
		b.reqs = append(b.reqs, q)
		b.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(q.Token, "good") {
			io.WriteString(w, `{"status":"1"}`)
		} else {
			io.WriteString(w, `{"status":"0"}`)
		}
	}))
	t.Cleanup(b.Close)
	return b
}

func (b *tokenBackend) find(token string) (tokenReq, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.reqs {
		if r.Token == token {
			return r, true
		}
	}
	return tokenReq{}, false
}

func withToken(u, token string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return u
	}
	q := pu.Query()
	q.Set("token", token)
	pu.RawQuery = q.Encode()
	return pu.String()
}

var partRe = regexp.MustCompile(`#EXT-X-PART:[^\n]*URI="([^"]+)"`)

// playlistURIs returns media segment URIs and finished part URIs.
func playlistURIs(body string) (segs, parts []string) {
	for _, l := range strings.Split(strings.ReplaceAll(body, "\r", ""), "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			segs = append(segs, l)
		}
	}
	for _, m := range partRe.FindAllStringSubmatch(body, -1) {
		parts = append(parts, m[1])
	}
	return
}

// resolve makes a playlist URI absolute against the playlist URL.
func resolve(playlist, ref string) string {
	b, _ := url.Parse(playlist)
	r, err := url.Parse(ref)
	if err != nil {
		return ref
	}
	return b.ResolveReference(r).String()
}

// item06: token backend request format, status "1", all protos, checked on
// every video path (Table 2), denial code.
func item06Token(t *testing.T) {
	t.Parallel()
	be := newTokenBackend(t)
	s, _ := liveServer(t, func(c Config) {
		c.Server()["token"] = map[string]any{"enable": true, "backend": be.URL}
	})
	base := s.Base + "/stream/live/channel/0/"

	// discover segment and part URLs with good tokens first
	hlsPl := doReq(t, "GET", withToken(base+"hls/live/index.m3u8", "good-discover-hls"), nil)
	if hlsPl.Code != 200 || !strings.Contains(string(hlsPl.Body), "#EXTM3U") {
		t.Fatalf("HLS playlist with good token: %d %q", hlsPl.Code, hlsPl.Body)
	}
	hlsSegs, _ := playlistURIs(string(hlsPl.Body))
	if len(hlsSegs) == 0 {
		t.Fatalf("no HLS segments: %s", hlsPl.Body)
	}
	hlsSeg := resolve(base+"hls/live/index.m3u8", hlsSegs[len(hlsSegs)-1])

	var llSeg, llPart string
	eventually(30*time.Second, func() bool {
		r := doReqNoFatal(withToken(base+"hlsll/live/index.m3u8", "good-discover-ll"))
		segs, parts := playlistURIs(string(r.Body))
		if len(segs) > 0 && len(parts) > 0 {
			llSeg = resolve(base+"hlsll/live/index.m3u8", segs[len(segs)-1])
			llPart = resolve(base+"hlsll/live/index.m3u8", parts[len(parts)-1])
			return true
		}
		return false
	})
	if llSeg == "" {
		t.Fatal("no HLS-LL segment/part in playlist")
	}

	type result struct {
		allowed bool
		code    int
		ct      string
		body    []byte
		close   int
	}
	httpGet := func(u string, okBody func([]byte) bool) func(token string) result {
		return func(token string) result {
			r := doReq(t, "GET", withToken(u, token), nil)
			return result{allowed: r.Code == 200 && okBody(r.Body), code: r.Code, ct: r.Header.Get("Content-Type"), body: r.Body}
		}
	}
	nonEmpty := func(b []byte) bool { return len(b) > 0 }
	m3u8 := func(b []byte) bool { return strings.Contains(string(b), "#EXTM3U") }
	do := map[string]func(token string) result{
		"hls_playlist":   httpGet(base+"hls/live/index.m3u8", m3u8),
		"hls_segment":    httpGet(hlsSeg, nonEmpty),
		"hlsll_playlist": httpGet(base+"hlsll/live/index.m3u8", m3u8),
		"hlsll_init":     httpGet(base+"hlsll/live/init.mp4", nonEmpty),
		"hlsll_segment":  httpGet(llSeg, nonEmpty),
		"hlsll_part":     httpGet(llPart, nonEmpty),
		"save":           httpGet(base+"save/mp4/fragment/1s", nonEmpty),
		"mse": func(token string) result {
			c, err := dialMSE(t, s.Base, "/stream/live/channel/0/mse?token="+url.QueryEscape(token), true)
			if err != nil {
				var status ws.StatusError
				if errors.As(err, &status) {
					return result{code: int(status)}
				}
				return result{code: -1, body: []byte(err.Error())}
			}
			defer c.Close()
			e, err := c.NextData(10 * time.Second)
			if err == nil {
				return result{allowed: true}
			}
			return result{close: e.Close}
		},
		"webrtc": func(token string) result {
			r := startWebRTC(t, s.Base, "/stream/live/channel/0/webrtc?token="+url.QueryEscape(token))
			return result{allowed: r.Code == 200 && r.AnswerSDP != "", code: r.Code, ct: r.ContentType, body: r.Body}
		},
	}

	for _, p := range tokenPaths {
		p := p
		t.Run(p.Name, func(t *testing.T) {
			good, bad := "good-"+p.Name, "bad-"+p.Name
			g := do[p.Name](good)
			if !g.allowed {
				t.Errorf("good token refused: code %d close %d body %.200q", g.code, g.close, g.body)
			}
			b := do[p.Name](bad)
			checked := tokenChecked(p)
			if !checked {
				// master hole: served without asking the backend
				if !b.allowed {
					t.Errorf("master serves %s without a token check, but bad token was refused (code %d)", p.Name, b.code)
				}
				if _, seen := be.find(bad); seen {
					t.Errorf("backend consulted for %s; master does not (Table 2)", p.Name)
				}
				return
			}
			if b.allowed {
				t.Errorf("bad token served on %s (Table 2)", p.Name)
			}
			if p.Name == "mse" {
				// Master drops TCP. Refactor authenticates before the upgrade.
				if !isMaster() {
					if b.code != http.StatusForbidden {
						t.Errorf("MSE bad token handshake HTTP %d, want 403: %s", b.code, b.body)
					}
				} else if b.close != 0 || b.code != 0 {
					t.Errorf("expected TCP close after upgrade, got HTTP %d close %d", b.code, b.close)
				}
			} else {
				if !tokenDenyHTTP.has(b.code) {
					t.Errorf("denial HTTP %d, want %v (Table 2)", b.code, tokenDenyHTTP)
				}
				if isMaster() && len(b.body) != 0 {
					t.Errorf("master denial body %q, want empty", b.body)
				}
				checkErrorEnvelope(t, "token denial", b.code, b.ct, b.body)
			}
			for _, tok := range []string{good, bad} {
				req, seen := be.find(tok)
				if !seen {
					t.Errorf("backend not consulted for token %s", tok)
					continue
				}
				if req.Method != "POST" || !strings.HasPrefix(req.ContentType, "application/json") {
					t.Errorf("backend request %s %q", req.Method, req.ContentType)
				}
				if req.Proto != p.Proto || req.Stream != "live" || req.Channel != "0" || req.IP != "127.0.0.1" {
					t.Errorf("backend request %s, want proto=%s stream=live channel=0 ip=127.0.0.1", req.Raw, p.Proto)
				}
			}
		})
	}
}
