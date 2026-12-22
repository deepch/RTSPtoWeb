package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Push targets are read, checked, saved and read back unchanged; URLs keep
// their & and ? as typed.
func TestPushRoundTrip(t *testing.T) {
	cfg, warnings, err := Parse([]byte(`{"streams": {"s": {"channels": {"0": {"url": "rtsp://cam/1",
	  "push": [{"url": "rtmp://a.rtmp.youtube.com/live2/abcd-efgh", "audio": "silent"},
	           {"url": "rtmps://live.example/app/key?token=1&x=2"}]}}}}}`))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("Parse: %v %v", err, warnings)
	}
	want := []Push{{URL: "rtmp://a.rtmp.youtube.com/live2/abcd-efgh", Audio: AudioSilent}, {URL: "rtmps://live.example/app/key?token=1&x=2"}}
	if got := cfg.Streams["s"].Channels["0"].Push; !reflect.DeepEqual(got, want) {
		t.Fatalf("push = %+v", got)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"push": [`) || !strings.Contains(string(data), "key?token=1&x=2") {
		t.Errorf("saved:\n%s", data)
	}
	back, _, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Streams, cfg.Streams) {
		t.Errorf("round trip: %+v != %+v", back.Streams, cfg.Streams)
	}
	// A channel without targets writes no "push" key.
	cfg.Streams["s"] = Stream{Channels: map[string]Channel{"0": {URL: "rtsp://cam/1"}}}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); strings.Contains(string(data), "push") {
		t.Errorf("empty push saved:\n%s", data)
	}
}

// Old configs have no push; channel_defaults never adds targets.
func TestPushOldConfigAndDefaults(t *testing.T) {
	cfg, _, err := Load("testdata/master-config.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range cfg.Streams {
		for n, ch := range s.Channels {
			if ch.Push != nil {
				t.Errorf("channel %s: push %+v", n, ch.Push)
			}
		}
	}
	c := &Config{ChannelDefaults: &Channel{Push: []Push{{URL: "rtmp://a/live/k"}}}}
	if got := c.Effective(Channel{URL: "rtsp://x"}); got.Push != nil {
		t.Errorf("defaults added push %+v", got.Push)
	}
}

func TestPushCheck(t *testing.T) {
	for _, tc := range []struct {
		push Push
		err  string
	}{
		{Push{URL: "rtmp://host/app/key"}, ""},
		{Push{URL: "rtmps://host:443/app/key", Audio: AudioNone}, ""},
		{Push{URL: "rtsp://host/app/secret-key"}, "not an rtmp://"},
		{Push{URL: "rtmp:///app/secret-key"}, "not an rtmp://"},
		{Push{URL: ""}, "not an rtmp://"},
		{Push{URL: "rtmp://host/app/key", Audio: "loud"}, `audio "loud"`},
	} {
		err := (&Config{}).CheckChannel("s", "0", Channel{URL: "rtsp://cam", Push: []Push{tc.push}})
		if tc.err == "" && err != nil || tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("%+v: %v, want %q", tc.push, err, tc.err)
		}
		// The key is not quoted in the error, which the API answers.
		if err != nil && strings.Contains(err.Error(), "secret-key") {
			t.Errorf("key in error: %v", err)
		}
	}
	if _, _, err := Parse([]byte(`{"streams": {"s": {"channels": {"0": {"url": "rtsp://cam", "push": [{"url": "http://x/y"}]}}}}}`)); err == nil {
		t.Error("Parse accepted an http push URL")
	}
}
