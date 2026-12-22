package server

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestClientSessions(t *testing.T) {
	e := newEnv(t, `{"streams":{"gate":{"channels":{"0":{"url":"rtsp://localhost/test","on_demand":true}}}}}`)
	ch, err := e.reg.Channel("gate", "0")
	if err != nil {
		t.Fatal(err)
	}
	a, ca := context.WithCancel(t.Context())
	defer ca()
	b, cb := context.WithCancel(t.Context())
	defer cb()
	defer e.srv.clients.track(ch, "MSE", ca)()
	leave := e.srv.clients.track(ch, "WEBRTC", cb)
	defer leave()
	got := e.do("GET", "/clients", "")
	var result struct{ Payload []viewerSession }
	if json.Unmarshal([]byte(got.body), &result) != nil || len(result.Payload) != 2 {
		t.Fatal(got)
	}
	for _, v := range result.Payload {
		if v.Stream != "gate" || v.Channel != "0" || v.ID == "" {
			t.Fatal(v.ID)
		}
		if v.Mode != "MSE" {
			continue
		}
		path := "/client/delete/" + v.ID
		req := httptest.NewRequest("DELETE", path, nil)
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		w := httptest.NewRecorder()
		e.srv.ServeHTTP(w, req)
		if w.Code != 403 || a.Err() != nil {
			t.Fatal(w.Code)
		}
		if e.do("DELETE", path, "").code != 200 || a.Err() == nil || b.Err() != nil {
			t.Fatal("wrong session canceled")
		}
		if e.do("DELETE", path, "").code != 404 {
			t.Fatal("stale id")
		}
	}
	leave()
	if a.Err() == nil || len(e.srv.clients.active) != 0 {
		t.Fatal("session leak")
	}
}
