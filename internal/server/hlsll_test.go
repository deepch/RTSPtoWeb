package server

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestHLSLLPlaylist(t *testing.T) {
	// 40ms frames, key frame every 10. Past two seconds the muxer closes a
	// segment and the parts of the edge are published.
	src := fakeVideo(t, 70, 10)
	h, err := NewHLSLL(src)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if h.mux == nil {
		t.Fatal("missing muxer")
	}
	if err := h.WriteFrom(src); err != nil {
		t.Fatal(err)
	}

	code, pl := get(t, h, "/index.m3u8")
	if code != http.StatusOK {
		t.Fatalf("playlist %d: %s", code, pl)
	}
	for _, want := range []string{
		`#EXT-X-MAP:URI="init.mp4"`,
		"#EXT-X-PART-INF:PART-TARGET=0.20000",
	} {
		if !strings.Contains(pl, want) {
			t.Errorf("playlist missing %s:\n%s", want, pl)
		}
	}
	if !regexp.MustCompile(`seg/\d+\.m4s`).MatchString(pl) {
		t.Errorf("playlist has no seg/{msn}.m4s:\n%s", pl)
	}
	if !regexp.MustCompile(`part/\d+\.\d+\.m4s`).MatchString(pl) {
		t.Errorf("playlist has no part/{msn}.{part}.m4s:\n%s", pl)
	}
	if strings.Contains(pl, "segment/") || strings.Contains(pl, "fragment/") {
		t.Errorf("playlist uses a legacy name:\n%s", pl)
	}

	code, init := get(t, h, "/init.mp4")
	if code != http.StatusOK || !strings.Contains(init, "ftyp") {
		t.Fatalf("init.mp4 %d (%d bytes)", code, len(init))
	}
}

func get(t *testing.T, h http.Handler, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec.Code, rec.Body.String()
}
