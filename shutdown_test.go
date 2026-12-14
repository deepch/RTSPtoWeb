package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/mp4"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// Real SPS/PPS of a 640x480 baseline stream (vdk av/relay relay_test.go).
var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

// frameSource is a camera that sends H.264 frames, a key frame every 10,
// until it is closed.
type frameSource struct {
	codecs  []av.CodecData
	packets chan *av.Packet
	once    sync.Once
	closed  chan struct{}
}

func (f *frameSource) Codecs() []av.CodecData     { return f.codecs }
func (f *frameSource) Packets() <-chan *av.Packet { return f.packets }
func (f *frameSource) Signals() <-chan int        { return nil }
func (f *frameSource) Close()                     { f.once.Do(func() { close(f.closed) }) }
func (f *frameSource) Bitrate() int64             { return 4000 }

func (f *frameSource) run() {
	for i := 0; ; i++ {
		nal := []byte{0x41, 0x9a, byte(i)}
		if i%10 == 0 {
			nal = []byte{0x65, 0x88, byte(i)}
		}
		pkt := &av.Packet{
			IsKeyFrame: i%10 == 0,
			Time:       time.Duration(i) * 40 * time.Millisecond,
			Data:       append([]byte{0, 0, 0, byte(len(nal))}, nal...),
		}
		select {
		case f.packets <- pkt:
		case <-f.closed:
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestShutdownFinishesRecording: a save/mp4 recording still running when
// the process stops leaves a valid MP4 with its index. The recording is
// held just before it writes the index, past the end of the channels
// (reg.Wait), so the test fails unless shutdown waits for it.
func TestShutdownFinishesRecording(t *testing.T) {
	saveDir := filepath.Join(t.TempDir(), "save")
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reg := streams.New(ctx, streams.Options{Relay: relay.Options{
		Dial: func(relay.Config) (relay.Source, error) {
			src := &frameSource{codecs: []av.CodecData{codec}, packets: make(chan *av.Packet), closed: make(chan struct{})}
			go src.run()
			return src, nil
		},
		Logf: func(string, ...any) {},
	}})
	if err := reg.AddStream("cam", config.Stream{Channels: map[string]config.Channel{"0": {URL: "fake://cam"}}}); err != nil {
		t.Fatal(err)
	}
	held, release := make(chan struct{}), make(chan struct{})
	srv := server.New(reg, server.Options{SaveDir: saveDir, BeforeMP4Trailer: func() {
		close(held)
		<-release
	}})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	httpSrv := &http.Server{Handler: srv}
	go httpSrv.Serve(ln)

	resp, err := http.Get("http://" + ln.Addr().String() + "/stream/cam/channel/0/save/mp4/fragment/1h")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save: %d %s", resp.StatusCode, body)
	}
	c, err := reg.Channel("cam", "0")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for c.Status().Viewers == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the recording did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond) // a few frames

	sctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	stopped := make(chan error, 1)
	go func() { stopped <- shutdown(sctx, cancel, []*http.Server{httpSrv}, srv, reg) }()
	select {
	case <-held: // the channel stopped and the recording is about to finish
	case <-time.After(3 * time.Second):
		t.Fatal("the recording did not end when the channels stopped")
	}
	reg.Wait() // the channels are gone and the recording still runs
	select {
	case err := <-stopped:
		t.Fatalf("shutdown returned while the recording was running: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("shutdown = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown did not return after the recording finished")
	}

	files, _ := filepath.Glob(filepath.Join(saveDir, "cam", "0", "*.mp4"))
	if len(files) != 1 {
		t.Fatalf("files %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	// Without the index the demuxer does not return; fail instead.
	if !bytes.Contains(data, []byte("moov")) {
		t.Fatalf("%s has no moov index", files[0])
	}
	d := mp4.NewDemuxer(bytes.NewReader(data))
	if codecs, err := d.Streams(); err != nil || len(codecs) != 1 || codecs[0].Type() != av.H264 {
		t.Fatalf("streams %v %v", codecs, err)
	}
	pkt, err := d.ReadPacket()
	if err != nil || !pkt.IsKeyFrame {
		t.Fatalf("first packet key %v: %v", pkt.IsKeyFrame, err)
	}
}
