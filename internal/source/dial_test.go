package source

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av/relay"
)

func TestScheme(t *testing.T) {
	for in, want := range map[string]string{
		"rtsp://h/p":  "rtsp",
		"RTMP://h/k":  "rtmp",
		" dvrip://h ": "dvrip",
		"srt://h:1":   "srt",
		"nothing":     "",
	} {
		if got := Scheme(in); got != want {
			t.Errorf("Scheme(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNotYet(t *testing.T) {
	for _, u := range []string{"rtmp://h/live/key", "dvrip://admin:@h:34567/?channel=0"} {
		if _, err := Dial(relay.Config{URL: u}); !errors.Is(err, ErrNotYet) {
			t.Errorf("Dial(%s) = %v", u, err)
		}
	}
}

// An rtmp:// channel stays in the hub and its stream error says why it
// does not play.
func TestNotYetReachesStreamError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := relay.NewHub(ctx, relay.Options{Dial: Dial, RetryDelay: 10 * time.Millisecond, CodecTimeout: 50 * time.Millisecond, Logf: func(string, ...any) {}})
	defer hub.Wait()
	defer cancel()
	if err := hub.Add("cam/0", relay.Config{URL: "rtmp://h/live/key"}); err != nil {
		t.Fatal(err)
	}
	st, ok := hub.Get("cam/0")
	if !ok {
		t.Fatal("stream not added")
	}
	wait, done := context.WithTimeout(ctx, 3*time.Second)
	defer done()
	for {
		_, err := st.Codecs(wait)
		if errors.Is(err, ErrNotYet) {
			if !strings.Contains(err.Error(), "rtmp://") {
				t.Errorf("error = %v", err)
			}
			return
		}
		if wait.Err() != nil {
			t.Fatalf("no ErrNotYet: %v", err)
		}
	}
}
