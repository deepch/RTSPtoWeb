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
	if err := h.AddViewer(); err != nil {
		t.Fatal(err)
	}
	if h.mux == nil {
		t.Fatal("viewer did not create a muxer")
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

func TestHLSLLMuxerRequiresViewer(t *testing.T) {
	src := fakeVideo(t, 70, 10)
	h, err := NewHLSLL(src)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if h.mux != nil {
		t.Fatal("muxer created with no viewer")
	}
	if err := h.WriteFrom(src); err != nil {
		t.Fatal(err)
	}
	if h.mux != nil {
		t.Fatal("writing with no viewer created a muxer")
	}
	code, _ := get(t, h, "/index.m3u8")
	if code != http.StatusNotFound {
		t.Fatalf("playlist without a viewer: %d", code)
	}

	if err := h.AddViewer(); err != nil {
		t.Fatal(err)
	}
	if h.mux == nil {
		t.Fatal("first viewer did not create a muxer")
	}
	first := h.mux
	if err := h.AddViewer(); err != nil {
		t.Fatal(err)
	}
	if h.mux != first {
		t.Fatal("second viewer created another muxer")
	}
	h.RemoveViewer()
	if h.mux != first {
		t.Fatal("muxer dropped while a viewer remains")
	}
	h.RemoveViewer()
	if h.mux != nil {
		t.Fatal("muxer kept after the last viewer left")
	}
	h.RemoveViewer()
	if h.mux != nil {
		t.Fatal("extra remove recreated a muxer")
	}
}

func get(t *testing.T, h http.Handler, target string) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec.Code, rec.Body.String()
}
