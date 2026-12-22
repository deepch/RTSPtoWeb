package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestOptionalUIControls(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		e := newEnv(t, `{"server":{},"streams":{"live":{"channels":{"0":{"url":"rtsp://camera/live","on_demand":true}}}}}`)
		e.srv.mux = http.NewServeMux()
		if enabled {
			e.srv.mux.Handle("POST /onvif/discover", http.NotFoundHandler())
			e.srv.mux.Handle("GET /stream/{uuid}/channel/{channel}/push", http.NotFoundHandler())
		}
		e.srv.uiRoutes()
		for _, page := range []string{"add", "edit/live"} {
			got := e.do("GET", "/ui/stream/"+page, "")
			if got.code != 200 || strings.Contains(got.body, "data-discover") != enabled || strings.Contains(got.body, "data-push") != (enabled && page != "add") {
				t.Errorf("wrong controls on %s with optional APIs enabled=%t (HTTP %d)", page, enabled, got.code)
			}
		}
	}
}
