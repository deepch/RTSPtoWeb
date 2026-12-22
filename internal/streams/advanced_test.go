package streams

import (
	"context"
	"testing"
	"time"

	"github.com/deepch/vdk/av/relay"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

func TestRTSPChannelOptions(t *testing.T) {
	cfg, _, err := config.Parse([]byte(`{"channel_defaults":{"udp":true,"retry_seconds":1},"streams":{"test":{"channels":{"0":{"url":"rtsps://localhost/live","audio":true,"insecure_skip_verify":true,"debug":true,"packet_timeout_seconds":1,"max_viewers":7}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	fake := newFakeDial(t)
	attempts := make(chan relay.Config, 4)
	reg := New(ctx, Options{Defaults: cfg.ChannelDefaults, Relay: relay.Options{
		Dial:       func(rc relay.Config) (relay.Source, error) { attempts <- rc; return fake.dial(rc) },
		RetryDelay: time.Minute, PacketTimeout: time.Minute,
	}})
	defer func() { cancel(); reg.Wait() }()
	if err := reg.AddStream("test", cfg.Streams["test"]); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for range 2 {
		select {
		case rc := <-attempts:
			if !rc.UDP || rc.DisableAudio || !rc.InsecureTLS || !rc.Debug || rc.MaxViewers != 7 {
				t.Fatalf("unexpected dial options: %+v", rc)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("silent camera did not reconnect")
		}
	}
	if time.Since(start) < 1900*time.Millisecond {
		t.Fatal("did not wait for both packet timeout and retry delay")
	}
}
