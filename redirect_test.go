package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRedirectHTTPSUsesConfiguredName(t *testing.T) {
	const name = "cams.example"
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:80/pages/player/hls/demo/0?token=secret", nil)
	req.Host = "evil.example"
	req.URL.Host = "evil.example:80"
	rr := httptest.NewRecorder()
	redirectHTTPS(name).ServeHTTP(rr, req)
	if rr.Code != http.StatusMovedPermanently {
		t.Fatalf("status %d", rr.Code)
	}
	loc := rr.Header().Get("Location")
	want := "https://cams.example/pages/player/hls/demo/0?token=secret"
	if loc != want {
		t.Fatalf("location %q", loc)
	}
	if strings.Contains(loc, "evil.example") || strings.Contains(loc, "127.0.0.1") {
		t.Fatalf("location used Host %q", loc)
	}
}
