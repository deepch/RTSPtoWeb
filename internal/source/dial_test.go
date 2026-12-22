package source

import (
	"errors"
	"testing"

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

// TestDialByScheme checks which dialer each scheme reaches; the dialers
// are replaced so that nothing connects.
func TestDialByScheme(t *testing.T) {
	saved := []relay.Dialer{dialRTSP, dialSRT, dialRTMP, dialDVRIP}
	t.Cleanup(func() { dialRTSP, dialSRT, dialRTMP, dialDVRIP = saved[0], saved[1], saved[2], saved[3] })
	var got string
	fake := func(name string) relay.Dialer {
		return func(relay.Config) (relay.Source, error) {
			got = name
			return nil, errors.New("fake")
		}
	}
	dialRTSP, dialSRT, dialRTMP, dialDVRIP = fake("rtsp"), fake("srt"), fake("rtmp"), fake("dvrip")
	for url, want := range map[string]string{
		"rtsp://h/p":              "rtsp",
		"RTSPS://h/p":             "rtsp",
		"srt://h:9000?streamid=a": "srt",
		"rtmp://h/live/key":       "rtmp",
		"rtmps://h/live/key":      "rtmp",
		"dvrip://admin:@h/Main":   "dvrip",
		"h/p":                     "rtsp",
	} {
		got = ""
		if _, err := Dial(relay.Config{URL: url}); err == nil {
			t.Errorf("Dial(%s): no error from the fake", url)
		}
		if got != want {
			t.Errorf("Dial(%s) used %q, want %q", url, got, want)
		}
	}
}
