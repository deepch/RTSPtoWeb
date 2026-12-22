package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func prefixes(t *testing.T, list ...string) []netip.Prefix {
	t.Helper()
	var out []netip.Prefix
	for _, v := range list {
		out = append(out, netip.MustParsePrefix(v))
	}
	return out
}

// TestClientIP: X-Forwarded-For and X-Real-IP count only from a trusted
// proxy, and the chain is read from the right.
func TestClientIP(t *testing.T) {
	local := prefixes(t, "127.0.0.1/32", "::1/128")
	for _, tc := range []struct {
		name    string
		remote  string
		trusted []netip.Prefix
		hdr     []string
		want    string
	}{
		{"forged XFF from an untrusted client", "203.0.113.9:4000", local,
			[]string{"X-Forwarded-For", "1.2.3.4"}, "203.0.113.9"},
		{"forged X-Real-IP from an untrusted client", "203.0.113.9:4000", local,
			[]string{"X-Real-IP", "1.2.3.4"}, "203.0.113.9"},
		{"client, proxy1 via a trusted proxy", "127.0.0.1:4000", prefixes(t, "127.0.0.1/32", "10.0.0.1/32"),
			[]string{"X-Forwarded-For", "198.51.100.7, 10.0.0.1"}, "198.51.100.7"},
		{"fake, client with one trusted proxy", "127.0.0.1:4000", local,
			[]string{"X-Forwarded-For", "6.6.6.6, 198.51.100.7"}, "198.51.100.7"},
		{"all trusted: leftmost", "127.0.0.1:4000", prefixes(t, "127.0.0.1/32", "10.0.0.0/8"),
			[]string{"X-Forwarded-For", "10.0.0.5, 10.0.0.6"}, "10.0.0.5"},
		{"two XFF headers are one chain", "127.0.0.1:4000", local,
			[]string{"X-Forwarded-For", "6.6.6.6", "X-Forwarded-For", "198.51.100.7"}, "198.51.100.7"},
		{"malformed entry stops the walk", "127.0.0.1:4000", prefixes(t, "127.0.0.1/32", "10.0.0.0/8"),
			[]string{"X-Forwarded-For", "6.6.6.6, garbage, 10.0.0.5"}, "127.0.0.1"},
		{"untrusted right of garbage wins", "127.0.0.1:4000", local,
			[]string{"X-Forwarded-For", "garbage, 198.51.100.7"}, "198.51.100.7"},
		{"entry with a port", "127.0.0.1:4000", local,
			[]string{"X-Forwarded-For", "198.51.100.7:5555"}, "198.51.100.7"},
		{"X-Real-IP from a trusted proxy", "127.0.0.1:4000", local,
			[]string{"X-Real-IP", "198.51.100.7"}, "198.51.100.7"},
		{"XFF wins over X-Real-IP", "127.0.0.1:4000", local,
			[]string{"X-Forwarded-For", "198.51.100.8", "X-Real-IP", "198.51.100.7"}, "198.51.100.8"},
		{"malformed X-Real-IP", "127.0.0.1:4000", local,
			[]string{"X-Real-IP", "nope"}, "127.0.0.1"},
		{"empty list trusts nobody", "127.0.0.1:4000", []netip.Prefix{},
			[]string{"X-Forwarded-For", "198.51.100.7"}, "127.0.0.1"},
		{"IPv6 proxy and client", "[::1]:4000", local,
			[]string{"X-Forwarded-For", "2001:db8::66, 2001:db8::7"}, "2001:db8::7"},
		{"IPv6 untrusted client", "[2001:db8::9]:4000", local,
			[]string{"X-Forwarded-For", "2001:db8::66"}, "2001:db8::9"},
		{"IPv6 trusted range", "[fd00::1]:4000", prefixes(t, "fd00::/8"),
			[]string{"X-Forwarded-For", "2001:db8::7, fd00::2"}, "2001:db8::7"},
		{"IPv4-mapped peer", "[::ffff:127.0.0.1]:4000", local,
			[]string{"X-Forwarded-For", "198.51.100.7"}, "198.51.100.7"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.remote
		for i := 0; i+1 < len(tc.hdr); i += 2 {
			r.Header.Add(tc.hdr[i], tc.hdr[i+1])
		}
		if got := clientIP(r, tc.trusted); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestTokenTrustedProxies: through the server, the ip sent to the backend
// cannot be forged by a client that is not a trusted proxy (the httptest
// peer 192.0.2.1 is not one by default).
func TestTokenTrustedProxies(t *testing.T) {
	b := newTokenBackend(t)
	for cfg, want := range map[string]string{
		`"token": {"enable": true, "cache_ttl": "0", "backend": "` + b.URL + `"}`:                                      "192.0.2.1",
		`"trusted_proxies": [], "token": {"enable": true, "cache_ttl": "0", "backend": "` + b.URL + `"}`:               "192.0.2.1",
		`"trusted_proxies": ["192.0.2.0/24"], "token": {"enable": true, "cache_ttl": "0", "backend": "` + b.URL + `"}`: "203.0.113.7",
	} {
		e := newEnv(t, `{"server": {`+cfg+`}, "streams": {}}`)
		e.srv.video("GET /test/{uuid}/{channel}", ProtoMSE, fakeHandler)
		e.do("GET", "/test/a/0?token=x", "", "X-Forwarded-For", "203.0.113.7")
		if req, _, _ := b.last(); req.IP != want {
			t.Errorf("%s: ip %q, want %q", cfg, req.IP, want)
		}
	}
}

// tokenCacheEnv is a server with the token cache and a clock under test
// control.
func tokenCacheEnv(t *testing.T, ttl string) (*testEnv, *tokenBackend, *time.Time) {
	b := newTokenBackend(t)
	e := newEnv(t, `{"server": {"trusted_proxies": ["192.0.2.1"], "token": {"enable": true, "cache_ttl": "`+ttl+`", "backend": "`+b.URL+`"}}, "streams": {}}`)
	e.srv.video("GET /test/{uuid}/{channel}", ProtoHLS, fakeHandler)
	now := time.Unix(1000, 0)
	e.srv.sec.tokens.now = func() time.Time { return now }
	return e, b, &now
}

func asked(b *tokenBackend) int { _, _, n := b.last(); return n }

// TestTokenCache: a grant is reused within cache_ttl and asked again
// after it; refusals, errors and an empty token are not cached; the key
// holds stream, channel, proto, token and ip.
func TestTokenCache(t *testing.T) {
	e, b, now := tokenCacheEnv(t, "10s")
	get := func(path string, hdr ...string) int { return e.do("GET", path, "", hdr...).code }

	if c := get("/test/a/0?token=t"); c != http.StatusOK {
		t.Fatalf("first: %d", c)
	}
	if c := get("/test/a/0?token=t"); c != http.StatusOK || asked(b) != 1 {
		t.Errorf("within ttl: %d, backend asked %d times, want 1", c, asked(b))
	}
	*now = now.Add(9 * time.Second)
	get("/test/a/0?token=t")
	if asked(b) != 1 {
		t.Errorf("at 9s: backend asked %d times", asked(b))
	}
	*now = now.Add(time.Second)
	get("/test/a/0?token=t")
	if asked(b) != 2 {
		t.Errorf("after ttl: backend asked %d times, want 2", asked(b))
	}

	// another stream, channel, token or ip is another entry
	n := asked(b)
	for _, tc := range []struct {
		path string
		hdr  []string
	}{
		{"/test/b/0?token=t", nil},
		{"/test/a/1?token=t", nil},
		{"/test/a/0?token=u", nil},
		{"/test/a/0?token=t", []string{"X-Forwarded-For", "203.0.113.7"}},
	} {
		get(tc.path, tc.hdr...)
		n++
		if asked(b) != n {
			t.Errorf("%s %v: served from the cache of another key", tc.path, tc.hdr)
		}
	}

	// a refusal is not cached: the next request asks again
	b.set(`{"status":"0"}`, 0)
	for range 2 {
		if c := get("/test/r/0?token=bad"); c != http.StatusForbidden {
			t.Errorf("refused: %d", c)
		}
	}
	if asked(b) != n+2 {
		t.Errorf("refusal cached: backend asked %d times, want %d", asked(b), n+2)
	}
	n += 2

	// a backend error is not cached
	b.set(`not json`, 0)
	get("/test/r/0?token=x")
	b.set(`{"status":"1"}`, 0)
	if c := get("/test/r/0?token=x"); c != http.StatusOK || asked(b) != n+2 {
		t.Errorf("after an error: %d, asked %d, want %d", c, asked(b), n+2)
	}
	n += 2

	// an empty token is not cached even when granted
	get("/test/a/0")
	get("/test/a/0")
	if asked(b) != n+2 {
		t.Errorf("empty token cached: asked %d, want %d", asked(b), n+2)
	}
}

// TestTokenCacheOff: cache_ttl "0" asks the backend every time.
func TestTokenCacheOff(t *testing.T) {
	e, b, _ := tokenCacheEnv(t, "0")
	for range 3 {
		e.do("GET", "/test/a/0?token=t", "")
	}
	if asked(b) != 3 {
		t.Errorf("asked %d times, want 3", asked(b))
	}
}

// TestTokenCacheBounded: the cache holds at most max entries, drops the
// oldest first and purges the expired ones.
func TestTokenCacheBounded(t *testing.T) {
	now := time.Unix(1000, 0)
	c := newTokenCache(10*time.Second, 100)
	c.now = func() time.Time { return now }
	key := func(i int) tokenRequest { return tokenRequest{Proto: ProtoHLS, Token: fmt.Sprint(i)} }
	for i := range 1000 {
		c.grant(key(i))
		if c.len() > 100 {
			t.Fatalf("%d entries after %d grants", c.len(), i+1)
		}
	}
	if c.granted(key(899)) || !c.granted(key(900)) || !c.granted(key(999)) {
		t.Error("not the oldest entries were evicted")
	}
	now = now.Add(10 * time.Second)
	c.grant(key(-1))
	if c.len() != 1 {
		t.Errorf("expired entries kept: %d", c.len())
	}

	if tokenCacheSize != 10000 {
		t.Errorf("tokenCacheSize = %d", tokenCacheSize)
	}
}

// TestTokenCacheRace: concurrent viewers share the cache safely.
func TestTokenCacheRace(t *testing.T) {
	c := newTokenCache(time.Second, 50)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 500 {
				k := tokenRequest{Token: strings.Repeat("x", g) + fmt.Sprint(i%70)}
				if !c.granted(k) {
					c.grant(k)
				}
			}
		}()
	}
	wg.Wait()
	if c.len() > 50 {
		t.Errorf("%d entries", c.len())
	}
}

// TestMaskSecretParams: passwd, secret and token in the camera URL query
// are masked in GET /streams and info, put back by an edit to the same
// address and refused (400) for another host, like password.
func TestMaskSecretParams(t *testing.T) {
	for _, key := range []string{"passwd", "secret", "token", "Token", "SECRET"} {
		raw := "rtsp://cam/live?ch=1&" + key + "=s3cr3tval"
		e := newEnv(t, `{"streams": {"s": {"channels": {"0": {"url": "`+raw+`", "on_demand": true}}}}}`)
		for _, p := range []string{"/streams", "/stream/s/info", "/stream/s/channel/0/info"} {
			got := e.do("GET", p, "")
			if strings.Contains(got.body, "s3cr3tval") || !strings.Contains(got.body, key+"=***") {
				t.Errorf("%s: %s: %s", key, p, got.body)
			}
		}
		url := func() string { return e.reg.Streams()["s"].Channels["0"].URL }

		got := e.do("POST", "/stream/s/channel/0/edit", `{"url": "rtsp://cam/live?ch=2&`+key+`=***"}`)
		if got.code != http.StatusOK || url() != "rtsp://cam/live?ch=2&"+key+"=s3cr3tval" {
			t.Errorf("%s: channel edit same address: %d %s, url %q", key, got.code, got.body, url())
		}
		got = e.do("POST", "/stream/s/edit", `{"channels": {"0": {"url": "rtsp://cam/live?ch=3&`+key+`=***"}}}`)
		if got.code != http.StatusOK || url() != "rtsp://cam/live?ch=3&"+key+"=s3cr3tval" {
			t.Errorf("%s: stream edit same address: %d %s, url %q", key, got.code, got.body, url())
		}
		for _, edit := range []struct{ path, body string }{
			{"/stream/s/channel/0/edit", `{"url": "rtsp://evil/live?` + key + `=***"}`},
			{"/stream/s/edit", `{"channels": {"0": {"url": "rtsp://evil/live?` + key + `=***"}}}`},
		} {
			got := e.do("POST", edit.path, edit.body)
			if _, p := envelope(t, got); got.code != http.StatusBadRequest || !strings.Contains(p.(string), errPasswordRequired.Error()) {
				t.Errorf("%s: %s to another host: %d %s", key, edit.path, got.code, got.body)
			}
		}
		if url() != "rtsp://cam/live?ch=3&"+key+"=s3cr3tval" {
			t.Errorf("%s: refused edit changed the url: %q", key, url())
		}
	}
}

// TestCrossSiteGET: the GET delete and reload routes refuse a browser on
// another site with 403 in the envelope; same-origin pages, listed
// cross_origin_domains and clients without browser headers work as in
// master. POST and DELETE are not affected.
func TestCrossSiteGET(t *testing.T) {
	const cfg = `{"server": {"cross_origin_domains": ["https://ui.example:8443", "panel.example"]}, "streams": {}}`
	routes := []string{"/stream/a/reload", "/stream/a/channel/0/reload", "/stream/a/channel/0/delete", "/stream/a/delete"}
	for _, tc := range []struct {
		name string
		hdr  []string
		code int
	}{
		{"cross-site fetch", []string{"Sec-Fetch-Site", "cross-site"}, http.StatusForbidden},
		{"cross-site with foreign origin", []string{"Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"}, http.StatusForbidden},
		{"same-origin", []string{"Sec-Fetch-Site", "same-origin", "Origin", "http://example.com"}, http.StatusOK},
		{"none (typed in the address bar)", []string{"Sec-Fetch-Site", "none"}, http.StatusOK},
		{"foreign Referer", []string{"Referer", "https://evil.example/page"}, http.StatusForbidden},
		{"foreign Origin", []string{"Origin", "https://evil.example"}, http.StatusForbidden},
		{"null Origin", []string{"Origin", "null"}, http.StatusForbidden},
		{"own Referer", []string{"Referer", "http://example.com/pages/stream/list"}, http.StatusOK},
		{"own Origin, other port", []string{"Origin", "http://example.com:8083"}, http.StatusOK},
		{"no headers", nil, http.StatusOK},
		{"cross_origin_domains origin", []string{"Origin", "https://ui.example:8443"}, http.StatusOK},
		{"cross_origin_domains bare host", []string{"Referer", "https://panel.example/x"}, http.StatusOK},
		{"cross_origin_domains, cross-site", []string{"Sec-Fetch-Site", "cross-site", "Origin", "https://ui.example:8443"}, http.StatusOK},
		{"forged X-Forwarded-Host from an untrusted peer", []string{"Origin", "https://evil.example", "X-Forwarded-Host", "evil.example"}, http.StatusForbidden},
	} {
		e := newEnv(t, cfg)
		for _, p := range routes {
			e.do("POST", "/stream/a/add", `{"channels":{"0":{"url":"rtsp://h/x","on_demand":true}}}`)
			got := e.do("GET", p, "", tc.hdr...)
			// reload of an on-demand channel and delete answer 200
			if got.code != tc.code {
				t.Errorf("%s: GET %s: %d %s, want %d", tc.name, p, got.code, got.body, tc.code)
			}
			if tc.code == http.StatusForbidden {
				if st, pl := envelope(t, got); st != 0 || pl != errCrossSite.Error() {
					t.Errorf("%s: body %s", tc.name, got.body)
				}
				if _, ok := e.reg.Streams()["a"]; !ok {
					t.Errorf("%s: refused delete removed the stream", tc.name)
				}
			}
		}
	}

	// a trusted proxy may name the public host in X-Forwarded-Host
	e := newEnv(t, `{"server": {"trusted_proxies": ["192.0.2.1"]}, "streams": {}}`)
	e.do("POST", "/stream/a/add", `{"channels":{"0":{"url":"rtsp://h/x","on_demand":true}}}`)
	if got := e.do("GET", "/stream/a/delete", "", "Origin", "https://cams.example", "X-Forwarded-Host", "cams.example"); got.code != http.StatusOK {
		t.Errorf("X-Forwarded-Host from a trusted proxy: %d %s", got.code, got.body)
	}

	// POST and DELETE are guarded by the JSON Content-Type and CORS instead
	e = newEnv(t, emptyConfig)
	for _, m := range []string{"POST", "DELETE"} {
		e.do("POST", "/stream/a/add", `{"channels":{"0":{"url":"rtsp://h/x","on_demand":true}}}`)
		if got := e.do(m, "/stream/a/delete", "", "Sec-Fetch-Site", "cross-site"); got.code != http.StatusOK {
			t.Errorf("%s delete: %d", m, got.code)
		}
	}
}
