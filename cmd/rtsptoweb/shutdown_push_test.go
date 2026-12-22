package main

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/h264parser"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/push"
	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// ingest is a fake RTMP server connection; Close is what shutdown must
// reach.
type ingest struct {
	mu      sync.Mutex
	packets int
	closed  bool
}

func (i *ingest) WriteHeader([]av.CodecData) error { return nil }
func (i *ingest) WritePacket(av.Packet) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.packets++
	return nil
}
func (i *ingest) TxBytes() uint64 { return 0 }
func (i *ingest) Close() error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.closed = true
	return nil
}

func (i *ingest) state() (int, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.packets, i.closed
}

// TestShutdownEndsPushes: shutdown closes the RTMP pushes of every channel
// and returns within its budget.
func TestShutdownEndsPushes(t *testing.T) {
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []*ingest
	m := push.NewManager(push.Options{Dial: func(context.Context, string) (push.Publisher, error) {
		mu.Lock()
		defer mu.Unlock()
		c := &ingest{}
		conns = append(conns, c)
		return c, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reg := streams.New(ctx, streams.Options{Output: m.Run, Relay: relay.Options{
		Dial: func(relay.Config) (relay.Source, error) {
			src := &frameSource{codecs: []av.CodecData{codec}, packets: make(chan *av.Packet), closed: make(chan struct{})}
			go src.run()
			return src, nil
		},
		Logf: func(string, ...any) {},
	}})
	targets := []config.Push{{URL: "rtmp://a/live/k1"}, {URL: "rtmp://b/live/k2"}}
	if err := reg.AddStream("cam", config.Stream{Channels: map[string]config.Channel{
		"0": {URL: "fake://cam0", Push: targets}, "1": {URL: "fake://cam1", Push: targets[:1]},
	}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		sending := len(conns) == 3
		for _, c := range conns {
			if n, _ := c.state(); n == 0 {
				sending = false
			}
		}
		mu.Unlock()
		if sending {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the pushes did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	srv := server.New(reg, server.Options{Push: m})
	sctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	start := time.Now()
	if err := shutdown(sctx, cancel, []*http.Server{{Handler: srv}}, srv, reg); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("shutdown took %v", d)
	}
	mu.Lock()
	defer mu.Unlock()
	for i, c := range conns {
		if _, closed := c.state(); !closed {
			t.Errorf("push %d still open after shutdown", i)
		}
	}
}
