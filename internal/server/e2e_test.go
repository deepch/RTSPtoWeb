package server

// The end-to-end tests are taken from RTSPtoWebRTC
// internal/server/e2e_test.go (github.com/deepch/RTSPtoWebRTC 46e6452): a
// pion peer stands in for the browser and plays a channel through the
// real vdk webrtcv4 muxer, on the route of master.

import (
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/pion/webrtc/v4"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// client is a browser stand-in built on pion.
type client struct {
	pc  *webrtc.PeerConnection
	got chan struct{}
}

func dialPlayer(t *testing.T, base, stream, channel string) *client {
	t.Helper()
	return dialPlayerWith(t, webrtc.NewAPI(), base, stream, channel)
}

func dialPlayerWith(t *testing.T, api *webrtc.API, base, stream, channel string) *client {
	t.Helper()
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	c := &client{pc: pc, got: make(chan struct{})}
	t.Cleanup(func() { pc.Close() })
	pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionSendrecv})
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if _, _, err := tr.ReadRTP(); err == nil {
			close(c.got)
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	pc.SetLocalDescription(offer)
	<-gathered

	target := base + "/stream/" + url.PathEscape(stream) + "/channel/" + url.PathEscape(channel) + "/webrtc"
	res, err := http.PostForm(target, url.Values{
		"data": {base64.StdEncoding.EncodeToString([]byte(pc.LocalDescription().SDP))},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("webrtc: %d %s", res.StatusCode, body)
	}
	answer, err := base64.StdEncoding.DecodeString(string(body))
	if err != nil {
		t.Fatal(err)
	}
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: string(answer)}); err != nil {
		t.Fatal(err)
	}
	return c
}

// e2eEnv runs a registry with one always-on channel "cam/0" over src and
// an HTTP server with the real WebRTC muxer.
func e2eEnv(t *testing.T, ctx context.Context, src *mediaSource, cfgJSON string, wo WebRTCOptions) (*streams.Channel, *httptest.Server) {
	t.Helper()
	cfg, _, err := config.Parse([]byte(cfgJSON))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(ctx)
	reg := streams.New(ctx, streams.Options{Relay: relay.Options{
		Dial: func(relay.Config) (relay.Source, error) { return src, nil },
		// The #565 test connects within this, even on a slow CI runner.
		PrepushMaxAge: 20 * time.Second,
		Logf:          func(string, ...any) {},
	}})
	t.Cleanup(func() { cancel(); reg.Wait() })
	if err := reg.AddStream("cam", config.Stream{Channels: map[string]config.Channel{"0": {URL: "rtsp://cam"}}}); err != nil {
		t.Fatal(err)
	}
	ch, err := reg.Channel("cam", "0")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(reg, Options{Config: cfg, WebRTC: wo}))
	t.Cleanup(ts.Close)
	return ch, ts
}

// idr is a key frame (AVCC, one IDR slice) like an RTSP camera sends.
var idr = []byte{0, 0, 0, 5, 0x65, 0x88, 0x84, 0x00, 0x33}

// feed sends key frames until ctx ends.
func feed(ctx context.Context, src *mediaSource) {
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	var pts time.Duration
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			pts += 40 * time.Millisecond
			src.packets <- &av.Packet{Idx: 0, Data: idr, IsKeyFrame: true, Time: pts}
		}
	}
}

func TestEndToEndWebRTC(t *testing.T) {
	if testing.Short() {
		t.Skip("WebRTC end-to-end test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := newMediaSource(h264(t))
	// An unreachable STUN server: the LAN must work without internet.
	ch, ts := e2eEnv(t, ctx, src, `{"server": {"ice_servers": ["stun:127.0.0.1:9"]}, "streams": {}}`, WebRTCOptions{})
	go feed(ctx, src)

	// Two browsers watch the same channel.
	a := dialPlayer(t, ts.URL, "cam", "0")
	b := dialPlayer(t, ts.URL, "cam", "0")
	for i, c := range []*client{a, b} {
		select {
		case <-c.got:
		case <-time.After(15 * time.Second):
			t.Fatalf("client %d got no RTP", i)
		}
	}
	if n := ch.Status().Viewers; n != 2 {
		t.Fatalf("viewers = %d, want 2", n)
	}

	// Closing a browser releases its viewer on the server.
	a.pc.Close()
	waitViewers(t, ch, 1)
}

// TestEndToEndFirstFrameFromGOP (issue #565): the answer does not wait for
// the whole ICE gathering (the STUN server never answers), and a browser
// of an always-on channel gets the cached key frame at once, though the
// camera sends nothing after it.
func TestEndToEndFirstFrameFromGOP(t *testing.T) {
	if testing.Short() {
		t.Skip("WebRTC end-to-end test")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := newMediaSource(h264(t))
	ch, ts := e2eEnv(t, ctx, src, `{"server": {"ice_servers": ["stun:127.0.0.1:9"]}, "streams": {}}`, WebRTCOptions{})

	// One key frame, then silence.
	eventually(t, "the source to connect", func() bool { return len(ch.Status().Codecs) == 1 })
	src.packets <- &av.Packet{Idx: 0, Data: idr, IsKeyFrame: true, Time: 40 * time.Millisecond}
	eventually(t, "relay to take the key frame", func() bool { return len(src.packets) == 0 })
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	c := dialPlayer(t, ts.URL, "cam", "0")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("offer to answer took %v: the answer waited for ICE", d)
	}
	select {
	case <-c.got:
	case <-time.After(15 * time.Second):
		t.Fatal("no RTP: the cached GOP was not sent")
	}
}

// freePort finds a port that is free for both UDP and TCP.
func freePort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 20; i++ {
		u, err := net.ListenUDP("udp", &net.UDPAddr{})
		if err != nil {
			t.Fatal(err)
		}
		port := u.LocalAddr().(*net.UDPAddr).Port
		u.Close()
		if l, err := net.ListenTCP("tcp", &net.TCPAddr{Port: port}); err == nil {
			l.Close()
			return port
		}
	}
	t.Fatal("no free port")
	return 0
}

// With webrtc_port every peer uses that one port, over UDP, or over TCP
// when the browser cannot use UDP.
func TestEndToEndSinglePort(t *testing.T) {
	if testing.Short() {
		t.Skip("WebRTC end-to-end test")
	}
	port := freePort(t)
	udpMux, tcpMux, err := ListenICE(port)
	if err != nil {
		t.Fatal(err)
	}
	defer udpMux.Close()
	defer tcpMux.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	src := newMediaSource(h264(t))
	_, ts := e2eEnv(t, ctx, src, `{"server": {}, "streams": {}}`, WebRTCOptions{ICEUDPMux: udpMux, ICETCPMux: tcpMux})
	go feed(ctx, src)

	for _, tc := range []struct {
		name  string
		nets  []webrtc.NetworkType
		proto string
	}{
		{"udp", []webrtc.NetworkType{webrtc.NetworkTypeUDP4}, "udp"},
		{"tcp only", []webrtc.NetworkType{webrtc.NetworkTypeTCP4}, "tcp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			se := webrtc.SettingEngine{}
			se.SetNetworkTypes(tc.nets)
			c := dialPlayerWith(t, webrtc.NewAPI(webrtc.WithSettingEngine(se)), ts.URL, "cam", "0")
			select {
			case <-c.got:
			case <-time.After(15 * time.Second):
				t.Fatal("no RTP")
			}
			pair, err := c.pc.SCTP().Transport().ICETransport().GetSelectedCandidatePair()
			if err != nil || pair == nil {
				t.Fatalf("selected pair: %v %v", pair, err)
			}
			if int(pair.Remote.Port) != port || pair.Remote.Protocol.String() != tc.proto {
				t.Fatalf("server candidate %s:%d/%s, want port %d/%s", pair.Remote.Address, pair.Remote.Port, pair.Remote.Protocol, port, tc.proto)
			}
		})
	}
}

// TestListenICEBusy: a taken webrtc_port is an error at start.
func TestListenICEBusy(t *testing.T) {
	l, err := net.ListenTCP("tcp", &net.TCPAddr{})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if _, _, err := ListenICE(l.Addr().(*net.TCPAddr).Port); err == nil {
		t.Fatal("ListenICE on a busy TCP port: no error")
	}
}

func waitViewers(t *testing.T, ch *streams.Channel, want int) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for ch.Status().Viewers != want {
		if time.Now().After(deadline) {
			t.Fatalf("viewers = %d, want %d", ch.Status().Viewers, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A later HTTP request must never change which channel an earlier peer
// releases. The old asynchronous handler read recycled route parameters.
func TestWebRTCCleanupAcrossChannels(t *testing.T) {
	if testing.Short() {
		t.Skip("WebRTC end-to-end test")
	}
	e := newHLSEnv(t, hlsCams)
	ts := httptest.NewServer(e.srv)
	defer ts.Close()
	first, _ := e.reg.Channel("cam", "0")
	second, _ := e.reg.Channel("lazy", "0")
	for range 2 {
		a := dialPlayer(t, ts.URL, "cam", "0")
		b := dialPlayer(t, ts.URL, "lazy", "0")
		waitViewers(t, first, 1)
		waitViewers(t, second, 1)
		a.pc.Close()
		waitViewers(t, first, 0)
		if second.Status().Viewers != 1 {
			t.Fatal("neighbor disconnected")
		}
		b.pc.Close()
		waitViewers(t, second, 0)
		eventually(t, "transport sessions to drain", func() bool {
			e.srv.clients.mu.Lock()
			defer e.srv.clients.mu.Unlock()
			return len(e.srv.clients.active) == 0
		})
	}
}
