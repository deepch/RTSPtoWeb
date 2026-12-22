package source

import (
	"net"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/rtmp"
)

// Test codecs, from RTMPtoWebRTC internal/server/server_test.go @ ea16376.
var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

func h264(t testing.TB) av.CodecData {
	t.Helper()
	c, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func aac(t testing.TB) av.CodecData {
	t.Helper()
	c, err := aacparser.NewCodecDataFromMPEG4AudioConfigBytes([]byte{0x12, 0x10})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestProjectCodecs(t *testing.T) {
	video := h264(t)
	audio := aac(t)
	out, remap := projectCodecs([]av.CodecData{audio, video}, true)
	if len(out) != 1 || out[0].Type() != av.H264 || remap[0] != -1 || remap[1] != 0 {
		t.Fatalf("disable audio: out=%v remap=%v", out, remap)
	}
	out, remap = projectCodecs([]av.CodecData{audio, video}, false)
	if len(out) != 2 || remap[0] != 0 || remap[1] != 1 {
		t.Fatalf("keep audio: out=%d remap=%v", len(out), remap)
	}
}

func TestDialRTMPRejectsNonRTMP(t *testing.T) {
	_, err := DialRTMP(relay.Config{URL: "rtsp://127.0.0.1/live"})
	if err == nil {
		t.Fatal("rtsp URL accepted")
	}
}

func TestDialRTMPUnreachableRedactsPassword(t *testing.T) {
	_, err := DialRTMP(relay.Config{URL: "rtmp://user:s3cret@127.0.0.1:1/live/none"})
	if err == nil {
		t.Fatal("unreachable publisher accepted")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("password leaked: %v", err)
	}
}

// TestDialRTMPReadsLocalPublisher plays a stream from an in-process RTMP
// server through Dial: format/rtmp publishes H.264 to itself. From
// RTMPtoWebRTC internal/server/dial_test.go @ ea16376.
func TestDialRTMPReadsLocalPublisher(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()

	pubc := make(chan *rtmp.Conn, 1)
	srv := &rtmp.Server{Addr: addr, HandlePlay: func(c *rtmp.Conn) { pubc <- c }}
	go srv.ListenAndServe()
	waitListen(t, addr)

	errc := make(chan error, 1)
	var src relay.Source
	go func() {
		s, err := Dial(relay.Config{URL: "rtmp://" + addr + "/live/cam", DisableAudio: true})
		if err != nil {
			errc <- err
			return
		}
		src = s
		errc <- nil
	}()

	var pub *rtmp.Conn
	select {
	case pub = <-pubc:
	case err := <-errc:
		t.Fatalf("dial: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("publisher was not asked to play")
	}
	defer pub.Close()

	codecs := []av.CodecData{h264(t), aac(t)}
	if err := pub.WriteHeader(codecs); err != nil {
		t.Fatal(err)
	}
	// WriteHeader leaves tags in the buffer. WriteTrailer only flushes.
	if err := pub.WriteTrailer(); err != nil {
		t.Fatal(err)
	}
	// format/rtmp's FLV prober ignores onMetaData and reports codecs only
	// after MaxProbePacketCount AV tags when HasVideo was never set.
	for i := 0; i < 30; i++ {
		pkt := av.Packet{
			Idx:        0,
			Data:       []byte{0, 0, 0, 5, 0x65, 0x88, 0x84, 0x00, 0x33},
			IsKeyFrame: true,
			Time:       time.Duration(i+1) * 40 * time.Millisecond,
		}
		if err := pub.WritePacket(pkt); err != nil {
			t.Fatal(err)
		}
	}

	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("client did not finish setup")
	}
	defer src.Close()

	got := src.Codecs()
	if len(got) != 1 || got[0].Type() != av.H264 {
		t.Fatalf("codecs = %v, want video only", got)
	}
	select {
	case p := <-src.Packets():
		if p.Idx != 0 || !p.IsKeyFrame || len(p.Data) == 0 {
			t.Fatalf("packet = %+v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no packet")
	}

	// The publisher goes away: the source signals a stop.
	pub.Close()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-src.Packets():
			continue
		case sig := <-src.Signals():
			if sig != relay.SignalStop {
				t.Fatalf("signal %d, want stop", sig)
			}
			return
		case <-deadline:
			t.Fatal("no stop after the publisher closed")
		}
	}
}

func waitListen(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 100*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("rtmp server %s: %v", addr, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRTMPPacketWithoutTrack(t *testing.T) {
	var s rtmpSession
	if s.mapTrack(&av.Packet{Idx: 0}) {
		t.Fatal("packet without metadata accepted")
	}
	s.remap = []int{-1, 0}
	for _, idx := range []int8{-1, 0, 2, 127} {
		if s.mapTrack(&av.Packet{Idx: idx}) {
			t.Fatal("unexpected track", idx)
		}
	}
	pkt := av.Packet{Idx: 1}
	if !s.mapTrack(&pkt) || pkt.Idx != 0 {
		t.Fatal("dropped valid video after invalid packet")
	}
}
