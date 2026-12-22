package server

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestWHEPVideo(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	src := newMediaSource(h264(t))
	ch, ts := e2eEnv(t, ctx, src, `{"server":{"ice_servers":[]}}`, WebRTCOptions{})
	go feed(ctx, src)
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	got := make(chan struct{})
	pc.OnTrack(func(track *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if _, _, err := track.ReadRTP(); err == nil {
			close(got)
		}
	})
	if _, err = pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gathered
	endpoint := ts.URL + "/stream/cam/channel/0/whep"
	request := func(method, path, token, content, body string, want int) (*http.Response, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", content)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, _ := io.ReadAll(res.Body)
		if res.StatusCode != want {
			t.Fatalf("%s got %d %s", method, res.StatusCode, data)
		}
		return res, string(data)
	}
	request("POST", endpoint, "one", "text/plain", "", 415)
	res, answer := request("POST", endpoint, "one", "application/sdp", pc.LocalDescription().SDP, 201)
	loc := ts.URL + res.Header.Get("Location")
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: answer}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-got:
	case <-time.After(10 * time.Second):
		t.Fatal("no video")
	}
	request("PATCH", loc, "one", trickle, "a=end-of-candidates\r\n", 204)
	request("DELETE", loc, "two", "", "", 404)
	request("DELETE", loc, "one", "", "", 200)
	request("DELETE", loc, "one", "", "", 404)
	waitViewers(t, ch, 0)
}

func TestWHEPAuthorization(t *testing.T) {
	b := newTokenBackend(t)
	e := newEnv(t, `{"server":{"token":{"enable":true,"backend":"`+b.URL+`"}},"streams":{}}`)
	path := "/stream/test/channel/0/whep"
	b.set(`{"status":"0"}`, 0)
	for _, method := range []string{"HEAD", "POST", "DELETE", "PATCH"} {
		target := path
		if method == "DELETE" || method == "PATCH" {
			target += "/session"
		}
		if r := e.do(method, target, "", "Authorization", "Bearer example"); r.code != 403 {
			t.Fatal(method, r.code)
		}
		if req, _, _ := b.last(); req.Proto != ProtoWebRTC || req.Token != "example" {
			t.Fatal("missing video authorization")
		}
	}
	if r := e.do("OPTIONS", path, ""); r.code != 204 || !strings.Contains(r.header.Get("Access-Control-Allow-Methods"), "PATCH") {
		t.Fatal("preflight failed")
	}
}
