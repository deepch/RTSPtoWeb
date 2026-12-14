//go:build parity

package parity

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// item11: on_demand start/stop, auto-reconnect, reload, edit restarts and
// replaces the whole stream.
func item11Lifecycle(t *testing.T) {
	t.Parallel()
	t.Run("on_demand_start_and_stop", func(t *testing.T) {
		t.Parallel()
		src := startRTMPSource(t)
		cfg := newConfig(t)
		cfg.AddStream("od", "od", map[string]map[string]any{"0": {"url": src.URL, "on_demand": true}})
		s := startServer(t, cfg)
		time.Sleep(3 * time.Second)
		if s.channelOnline("od", "0") {
			t.Fatal("on_demand channel online without viewers")
		}
		c, err := dialMSE(t, s.Base, "/stream/od/channel/0/mse", true)
		if err != nil {
			t.Fatal(err)
		}
		readMSEStart(t, c)
		if !eventually(10*time.Second, func() bool { return s.channelOnline("od", "0") }) {
			t.Fatal("channel not online with a viewer")
		}
		c.Close()
		left := time.Now()
		if !eventually(75*time.Second, func() bool { return !s.channelOnline("od", "0") }) {
			t.Fatal("on_demand channel still online 75 s after the last viewer left")
		}
		t.Logf("stopped %v after the last viewer left", time.Since(left))
	})
	t.Run("auto_reconnect", func(t *testing.T) {
		t.Parallel()
		s, src := liveServer(t)
		if !eventually(10*time.Second, func() bool { return s.channelOnline("live", "0") }) {
			t.Fatal("not online")
		}
		src.Pause()
		if !eventually(40*time.Second, func() bool { return !s.channelOnline("live", "0") }) {
			t.Fatal("still online 40 s after the source went away")
		}
		src.Resume()
		if !eventually(40*time.Second, func() bool { return s.channelOnline("live", "0") }) {
			t.Fatal("did not reconnect within 40 s")
		}
		c, err := dialMSE(t, s.Base, "/stream/live/channel/0/mse", true)
		if err != nil {
			t.Fatal(err)
		}
		readMSEStart(t, c)
	})
	t.Run("reload", func(t *testing.T) {
		t.Parallel()
		s, _ := liveServer(t)
		for _, p := range []string{"/stream/live/reload", "/stream/live/channel/0/reload"} {
			r := s.API("GET", p, nil)
			if st, _, _ := r.Envelope(); r.Code != 200 || st != 1 {
				t.Fatalf("%s: %d %s", p, r.Code, r.Body)
			}
			time.Sleep(time.Second)
			if !eventually(30*time.Second, func() bool { return s.channelOnline("live", "0") }) {
				t.Fatalf("not online 30 s after %s", p)
			}
		}
		waitCodecs(t, s, "live", "0")
	})
	t.Run("edit_replaces_whole_stream_and_restarts", func(t *testing.T) {
		t.Parallel()
		src := startRTMPSource(t)
		cfg := newConfig(t)
		cfg.AddStream("e", "before", map[string]map[string]any{
			"0": {"url": deadURL, "on_demand": false},
			"1": {"url": deadURL, "on_demand": true},
		})
		s := startServer(t, cfg)
		r := s.API("POST", "/stream/e/edit", map[string]any{"name": "after", "channels": map[string]any{"0": map[string]any{"url": src.URL, "on_demand": false}}})
		if r.Code != 200 {
			t.Fatalf("edit: %d %s", r.Code, r.Body)
		}
		info := s.API("GET", "/stream/e/info", nil)
		_, p, _ := info.Envelope()
		m, _ := p.(map[string]any)
		chs, _ := m["channels"].(map[string]any)
		if m["name"] != "after" || len(chs) != 1 || chs["0"] == nil {
			t.Errorf("after edit info %s, want only channel 0 named after", info.Body)
		}
		saved, _ := s.ReadConfig()
		sc := saved["streams"].(map[string]any)["e"].(map[string]any)["channels"].(map[string]any)
		if len(sc) != 1 {
			t.Errorf("saved channels %v, want only 0", sc)
		}
		// the edited channel is restarted with the new URL
		if !eventually(30*time.Second, func() bool { return s.channelOnline("e", "0") }) {
			t.Fatal("edited channel not online with the new URL")
		}
		// channel edit back to a dead URL restarts it again
		r = s.API("POST", "/stream/e/channel/0/edit", map[string]any{"url": deadURL, "on_demand": false})
		if r.Code != 200 {
			t.Fatalf("channel edit: %d %s", r.Code, r.Body)
		}
		if !eventually(30*time.Second, func() bool { return !s.channelOnline("e", "0") }) {
			t.Fatal("channel still online after edit to a dead URL")
		}
	})
}

// item12: save to mp4 and the file name.
func item12SaveMP4(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, s *Server, id, codec string) {
		r := s.Do("GET", "/stream/"+id+"/channel/0/save/mp4/fragment/4s", nil)
		if r.Code != 200 || string(r.Body) != "await save started" {
			t.Fatalf("save: %d %q, want 200 \"await save started\"", r.Code, r.Body)
		}
		dir := filepath.Join(s.Dir, "save", id, "0")
		var file string
		var last int64 = -1
		ok := eventually(25*time.Second, func() bool {
			m, _ := filepath.Glob(filepath.Join(dir, "*.mp4"))
			if len(m) == 0 {
				return false
			}
			file = m[0]
			fi, err := os.Stat(file)
			if err != nil {
				return false
			}
			done := fi.Size() > 0 && fi.Size() == last && time.Since(fi.ModTime()) > 2*time.Second
			last = fi.Size()
			return done
		})
		if !ok {
			t.Fatalf("no finished mp4 in %s", dir)
		}
		name := filepath.Base(file)
		if colon := strings.Contains(name, ":"); colon != mp4NameHasColon {
			t.Errorf("file name %q has colon=%v, want %v (Table 8)", name, colon, mp4NameHasColon)
		}
		p := ffprobeFile(t, file)
		if !p.hasCodec(codec) || p.Seconds < 2 {
			t.Errorf("mp4 %s: %+v, want %s and ≥2 s", name, p, codec)
		}
	}
	t.Run("h264", func(t *testing.T) {
		t.Parallel()
		s, _ := liveServer(t)
		check(t, s, "live", "h264")
	})
	t.Run("h265", func(t *testing.T) {
		t.Parallel()
		s := rtspServer(t, "h265")
		check(t, s, "cam", "hevc")
	})
}
