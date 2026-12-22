package server

import (
	"net/http"
	"strings"
	"sync"
	"testing"
)

// Exercise template iteration while both stream and channel maps change
// (#266, #533). A reader may see either snapshot, but never a partial one.
func TestCatalogDuringEdits(t *testing.T) {
	e := newEnv(t, `{"server":{"http_demo":true},"streams":{"fixed":{"name":"Lobby","channels":{"0":{"url":"fake://fixed"}}}}}`)
	var readers sync.WaitGroup
	start := make(chan struct{})
	for _, path := range []string{"/", "/ui/stream/list", "/ui/multiview"} {
		readers.Go(func() {
			<-start
			for range 40 {
				got := e.do("GET", path, "")
				if got.code != http.StatusOK || !strings.Contains(got.body, "Lobby") {
					t.Errorf("%s: status %d, missing fixed camera or failed render", path, got.code)
					return
				}
			}
		})
	}
	close(start)
	defer readers.Wait()
	for range 20 {
		for _, step := range []struct{ path, body string }{
			{"/stream/temp/add", `{"name":"Temp","channels":{"0":{"url":"fake://temp"}}}`},
			{"/stream/fixed/channel/1/add", `{"url":"fake://other","on_demand":true}`},
			{"/stream/fixed/channel/1/delete", ""},
			{"/stream/temp/delete", ""},
		} {
			if got := e.do("POST", step.path, step.body); got.code != http.StatusOK {
				t.Fatalf("%s: %d %s", step.path, got.code, got.body)
			}
		}
	}
}

// Switching an active channel to on-demand must survive subsequent saves (#72).
func TestPersistentToOnDemand(t *testing.T) {
	e := newEnv(t, `{"server":{},"streams":{"cam":{"channels":{"0":{"url":"fake://cam"}}}}}`)
	for _, flag := range []string{"true", "false", "true"} {
		body := `{"channels":{"0":{"url":"fake://cam","on_demand":` + flag + `}}}`
		if got := e.do("POST", "/stream/cam/edit", body); got.code != http.StatusOK {
			t.Fatal(got.body)
		}
		if got := e.do("GET", "/stream/cam/reload", ""); got.code != http.StatusOK {
			t.Fatal(got.body)
		}
		live := e.reg.Streams()["cam"].Channels["0"]
		saved := e.savedStreams()["cam"].Channels["0"]
		if live.URL != "fake://cam" || saved.URL != live.URL || live.OnDemand != (flag == "true") || saved.OnDemand != live.OnDemand {
			t.Fatalf("on_demand=%s: live=%v saved=%v", flag, live.OnDemand, saved.OnDemand)
		}
	}
}
