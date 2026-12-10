package catalog

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/h264parser"
)

var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
)

func TestRelayName(t *testing.T) {
	if got := RelayName("a/b", "c d"); got != "a%2Fb/c%20d" {
		t.Fatalf("name %s", got)
	}
	if RelayName("a/b", "c") == RelayName("a", "b/c") {
		t.Fatal("escaped ids collided")
	}
	if RelayName("plain", "0") != "plain/0" {
		t.Fatal("plain name")
	}
}

func TestHubTimeouts(t *testing.T) {
	opts := hubOptions(func(relay.Config) (relay.Source, error) { return nil, errors.New("unused") })
	if opts.Dial == nil {
		t.Fatal("dial")
	}
	if opts.RetryDelay != time.Second || opts.IdleTimeout != 20*time.Second || opts.PacketTimeout != 20*time.Second || opts.CodecTimeout != 10*time.Second {
		t.Fatalf("timeouts %+v", opts)
	}
}

func TestOnDemandStaysDownUntilCodecs(t *testing.T) {
	d := newDialer(t)
	body := `{
		"channel_defaults": {"audio": true, "udp": true, "insecure_skip_verify": true},
		"streams": {
			"cam/1": {
				"name": "front",
				"channels": {
					"ch 2": {
						"url": "rtsp://127.0.0.1/quiet",
						"on_demand": true,
						"audio": false,
						"udp": false,
						"debug": true
					}
				}
			}
		}
	}`
	cat, _ := openBody(t, body, d.dial)
	st, ok := cat.Relay("cam/1", "ch 2")
	if !ok {
		t.Fatal("missing relay")
	}
	if st.Name() != RelayName("cam/1", "ch 2") {
		t.Fatalf("relay name %s", st.Name())
	}
	time.Sleep(50 * time.Millisecond)
	if d.count() != 0 {
		t.Fatalf("on-demand dialed %d times with no viewer", d.count())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	codecs, err := st.Codecs(ctx)
	if err != nil || len(codecs) != 1 {
		t.Fatalf("codecs %v %v", codecs, err)
	}
	if d.count() != 1 {
		t.Fatalf("dials %d", d.count())
	}
	cfg, ok := d.last("rtsp://127.0.0.1/quiet")
	if !ok {
		t.Fatal("dial config")
	}
	if !cfg.OnDemand || !cfg.DisableAudio || cfg.UDP || !cfg.Debug || !cfg.InsecureTLS {
		t.Fatalf("relay config %+v", cfg)
	}
	if err := cat.Save(); err != nil {
		t.Fatal(err)
	}

	saved, err := os.ReadFile(cat.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), `"cam/1"`) || !strings.Contains(string(saved), `"ch 2"`) {
		t.Fatalf("json joined the ids: %s", saved)
	}
	if strings.Contains(string(saved), "cam%2F1") || strings.Contains(string(saved), "ch%202") {
		t.Fatalf("json stored the relay name: %s", saved)
	}
	if !strings.Contains(string(saved), "rtsp://127.0.0.1/quiet") {
		t.Fatalf("channel url changed: %s", saved)
	}
}

func TestExplicitValueOverridesDefaults(t *testing.T) {
	d := newDialer(t)
	body := `{
		"channel_defaults": {
			"audio": true,
			"on_demand": true,
			"udp": true,
			"insecure_skip_verify": true,
			"url": "rtsp://127.0.0.1/default"
		},
		"streams": {
			"s": {
				"channels": {
					"keep": {"name": "inherited"},
					"own": {
						"name": "override",
						"url": "rtsp://127.0.0.1/own",
						"audio": false,
						"on_demand": false,
						"udp": false,
						"insecure_skip_verify": false,
						"debug": true
					}
				}
			}
		}
	}`
	cat, _ := openBody(t, body, d.dial)
	cfg := cat.Config()
	keep := cfg.Streams["s"].Channels["keep"]
	if keep.Name != "inherited" || keep.URL != "rtsp://127.0.0.1/default" || !keep.Audio || !keep.OnDemand || !keep.UDP || !keep.InsecureSkipVerify || keep.Debug {
		t.Fatalf("inherited %+v", keep)
	}
	own := cfg.Streams["s"].Channels["own"]
	if own.Audio || own.OnDemand || own.UDP || own.InsecureSkipVerify || !own.Debug || own.URL != "rtsp://127.0.0.1/own" {
		t.Fatalf("override %+v", own)
	}

	eventually(t, "always-on dial", func() bool { return d.count() >= 1 })
	time.Sleep(50 * time.Millisecond)
	if _, ok := d.last("rtsp://127.0.0.1/default"); ok {
		t.Fatal("inherited on-demand channel dialed")
	}
	got, ok := d.last("rtsp://127.0.0.1/own")
	if !ok {
		t.Fatal("override did not dial")
	}
	if got.OnDemand || !got.DisableAudio || got.UDP || got.InsecureTLS || !got.Debug {
		t.Fatalf("override relay %+v", got)
	}
}

func TestEditCancelsOnlyThatChannel(t *testing.T) {
	d := newDialer(t)
	body := `{
		"streams": {
			"s": {
				"channels": {
					"a": {"url": "rtsp://127.0.0.1/a", "audio": true},
					"b": {"url": "rtsp://127.0.0.1/b", "audio": true}
				}
			}
		}
	}`
	cat, _ := openBody(t, body, d.dial)
	eventually(t, "both channels", func() bool { return d.count() == 2 })
	first := d.sources()
	if len(first) != 2 {
		t.Fatalf("sources %d", len(first))
	}

	ch := cat.Config().Streams["s"].Channels["a"]
	ch.URL = "rtsp://127.0.0.1/a2"
	if err := cat.PutChannel("s", "a", ch); err != nil {
		t.Fatal(err)
	}
	eventually(t, "edited channel to dial again", func() bool { return d.count() == 3 })
	if !first[0].closed.Load() && !first[1].closed.Load() {
		t.Fatal("edit did not close the old source")
	}
	closed := 0
	for _, src := range first {
		if src.closed.Load() {
			closed++
		}
	}
	if closed != 1 {
		t.Fatalf("edit closed %d sources, want the edited channel only", closed)
	}
	got, ok := d.last("rtsp://127.0.0.1/a2")
	if !ok || got.DisableAudio {
		t.Fatalf("new dial %+v ok=%v", got, ok)
	}
	if _, ok := cat.Relay("s", "b"); !ok {
		t.Fatal("other channel was removed")
	}
}

func TestDeleteWaitsAndReloadRebuilds(t *testing.T) {
	d := newDialer(t)
	body := `{
		"streams": {
			"s": {"channels": {"a": {"url": "rtsp://127.0.0.1/a", "audio": true}}},
			"other": {"channels": {"b": {"url": "rtsp://127.0.0.1/b", "audio": true}}}
		}
	}`
	cat, path := openBody(t, body, d.dial)
	eventually(t, "two streams", func() bool { return d.count() == 2 })
	before := d.sources()

	if err := cat.DeleteChannel("s", "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := cat.Relay("s", "a"); ok {
		t.Fatal("deleted channel still has a hub")
	}
	if !closedCount(before, 1) {
		t.Fatal("delete returned before the source closed")
	}
	if _, ok := cat.Relay("other", "b"); !ok {
		t.Fatal("other stream was stopped")
	}

	next := `{
		"streams": {
			"s": {"channels": {"a": {"url": "rtsp://127.0.0.1/reloaded", "audio": false}}},
			"other": {"channels": {"b": {"url": "rtsp://127.0.0.1/b", "audio": true}}}
		}
	}`
	if err := os.WriteFile(path, []byte(next), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cat.Reload(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "reload dials", func() bool { return d.count() >= 4 })
	if !closedCount(before, 2) {
		t.Fatal("reload returned before the old sources closed")
	}
	got, ok := d.last("rtsp://127.0.0.1/reloaded")
	if !ok || !got.DisableAudio {
		t.Fatalf("reloaded config %+v ok=%v", got, ok)
	}
	if _, ok := cat.Relay("other", "b"); !ok {
		t.Fatal("reloaded stream missing")
	}
}

func TestReloadKeepsHubsWhenFileIsBroken(t *testing.T) {
	d := newDialer(t)
	cat, path := openBody(t, `{"streams":{"s":{"channels":{"a":{"url":"rtsp://127.0.0.1/a","audio":true}}}}}`, d.dial)
	eventually(t, "dial", func() bool { return d.count() == 1 })
	src := d.sources()[0]
	if err := os.WriteFile(path, []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cat.Reload(); err == nil {
		t.Fatal("broken file reloaded")
	}
	if src.closed.Load() {
		t.Fatal("broken reload stopped the hub")
	}
	if _, ok := cat.Relay("s", "a"); !ok {
		t.Fatal("channel gone")
	}
}

func TestRenameDoesNotRestartHub(t *testing.T) {
	d := newDialer(t)
	cat, _ := openBody(t, `{"streams":{"s":{"name":"old","channels":{"a":{"url":"rtsp://127.0.0.1/a","audio":true}}}}}`, d.dial)
	eventually(t, "dial", func() bool { return d.count() == 1 })
	src := d.sources()[0]
	if err := cat.PutStream("s", "new"); err != nil {
		t.Fatal(err)
	}
	if cat.Config().Streams["s"].Name != "new" {
		t.Fatal("name")
	}
	if d.count() != 1 || src.closed.Load() {
		t.Fatal("rename restarted the hub")
	}
	if _, ok := cat.Relay("s", "a"); !ok {
		t.Fatal("relay")
	}
}

func TestSaveRoundTrip(t *testing.T) {
	d := newDialer(t)
	body := `{
		"server": {
			"debug": true,
			"log_level": "warning",
			"http_debug": true,
			"http_dir": "web",
			"http_demo": true,
			"http_login": "demo",
			"http_password": "demo",
			"http_auth": false,
			"http_port": ":8083",
			"https": true,
			"https_port": ":8443",
			"https_cert": "fixture.crt",
			"https_key": "fixture.key",
			"https_auto_tls": false,
			"https_auto_tls_name": "",
			"rtsp_port": ":5541",
			"ice_servers": ["stun:stun.example:19302"],
			"ice_username": "user",
			"ice_credential": "secret",
			"ice_candidates": ["127.0.0.1:5000"],
			"token": {"enable": true, "backend": "http://127.0.0.1/auth"},
			"webrtc_port_min": 40000,
			"webrtc_port_max": 40010
		},
		"channel_defaults": {"audio": true, "on_demand": true},
		"streams": {
			"cam/1": {
				"name": "front",
				"channels": {
					"0": {"url": "rtsp://127.0.0.1/a"},
					"1": {"url": "rtsp://127.0.0.1/b", "audio": false, "on_demand": false, "debug": true}
				}
			}
		}
	}`
	cat, path := openBody(t, body, d.dial)
	if len(cat.Warnings()) != 0 {
		t.Fatalf("warnings %v", cat.Warnings())
	}
	before := cat.Config()
	if err := cat.Save(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "http_dir") || strings.Contains(string(raw), "http_debug") {
		t.Fatalf("saved keys the reader does not store: %s", raw)
	}
	if strings.Contains(string(raw), "cam%2F1") {
		t.Fatalf("saved relay name: %s", raw)
	}
	got, warnings, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	if !reflect.DeepEqual(got.Server, before.Server) || !reflect.DeepEqual(got.Streams, before.Streams) || !reflect.DeepEqual(got.ChannelDefaults, before.ChannelDefaults) {
		t.Fatalf("round trip\n got %+v\n want %+v", got, before)
	}
	if got.Streams["cam/1"].Channels["0"].Audio != true || got.Streams["cam/1"].Channels["0"].OnDemand != true {
		t.Fatal("inherited channel")
	}
	if got.Streams["cam/1"].Channels["1"].Audio || got.Streams["cam/1"].Channels["1"].OnDemand {
		t.Fatal("explicit false was lost")
	}

	if err := cat.Reload(); err != nil {
		t.Fatal(err)
	}
	if len(cat.Warnings()) != 0 {
		t.Fatalf("warnings after reload %v", cat.Warnings())
	}
}

func TestOpenRejectsAnyWarning(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{name: "unknown root", body: `{"nope": true}`, want: "nope"},
		{name: "auth typo", body: `{"server":{"http_authen": true}}`, want: "http_authen"},
		{name: "verify typo", body: `{"streams":{"s":{"channels":{"0":{"url":"rtsp://127.0.0.1/a","on_demand":true,"insecure_skip_verfy":true}}}}}`, want: "insecure_skip_verfy"},
		{name: "defaults typo", body: `{"server":{"defaults":{"audio":true,"audoi":true}}}`, want: "server.defaults.audoi"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			cat, err := Open(path, nil)
			if cat != nil {
				cat.Close()
			}
			if !errors.Is(err, ErrConfigWarning) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v", err)
			}
		})
	}
}

func TestRepositoryConfigOpens(t *testing.T) {
	cat, err := Open(filepath.Join("..", "..", "config.json"), newDialer(t).dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)
	if len(cat.Warnings()) != 0 {
		t.Fatalf("warnings %v", cat.Warnings())
	}
	cfg := cat.Config()
	if !cfg.ChannelDefaults.Audio {
		t.Fatalf("defaults %+v", cfg.ChannelDefaults)
	}
	ch, ok := cfg.Streams["27aec28e-6181-4753-9acd-0456a75f0289"].Channels["0"]
	if !ok || ch.URL == "" || !ch.Audio {
		t.Fatalf("channel %+v ok=%v", ch, ok)
	}
	if _, ok := cat.Relay("27aec28e-6181-4753-9acd-0456a75f0289", "0"); !ok {
		t.Fatal("relay")
	}
}

func TestReloadRejectsWarnings(t *testing.T) {
	d := newDialer(t)
	cat, path := openBody(t, `{"streams":{"s":{"channels":{"a":{"url":"rtsp://127.0.0.1/a","audio":true}}}}}`, d.dial)
	eventually(t, "dial", func() bool { return d.count() == 1 })
	src := d.sources()[0]
	if err := os.WriteFile(path, []byte(`{"server":{"http_authen":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cat.Reload(); !errors.Is(err, ErrConfigWarning) {
		t.Fatalf("reload %v", err)
	}
	if src.closed.Load() {
		t.Fatal("warning stopped the running hub")
	}
	if _, ok := cat.Relay("s", "a"); !ok {
		t.Fatal("channel gone")
	}
	if cat.Config().Streams["s"].Channels["a"].URL != "rtsp://127.0.0.1/a" {
		t.Fatal("config was replaced")
	}
}

func TestURLQueryIsPreserved(t *testing.T) {
	const raw = "rtsp://user:pass@host/cam/realmonitor?channel=7&subtype=0"
	d := newDialer(t)
	cat, path := openBody(t, `{
		"streams": {"s": {"channels": {"0": {"url": "`+raw+`", "on_demand": true}}}}
	}`, d.dial)
	if got := cat.Config().Streams["s"].Channels["0"].URL; got != raw {
		t.Fatalf("loaded %q", got)
	}
	if err := cat.Save(); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), `\u0026`) || !strings.Contains(string(saved), "channel=7&subtype=0") {
		t.Fatalf("url was escaped or cut: %s", saved)
	}
	got, warnings, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings %v", warnings)
	}
	if got.Streams["s"].Channels["0"].URL != raw {
		t.Fatalf("reloaded %q", got.Streams["s"].Channels["0"].URL)
	}
}

func TestSaveWritesTheLoadedPath(t *testing.T) {
	const body = `{"streams":{"s":{"channels":{"0":{"url":"rtsp://127.0.0.1/a","on_demand":true}}}}}`
	const next = "rtsp://user:pass@host/cam/realmonitor?channel=7&subtype=0"

	t.Run("absolute", func(t *testing.T) {
		dir := t.TempDir()
		loaded := filepath.Join(dir, "etc", "server", "config.json")
		if err := os.MkdirAll(filepath.Dir(loaded), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loaded, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		work := t.TempDir()
		t.Chdir(work)
		assertSavedAwayFromWorkdir(t, loaded, work, next)
	})

	t.Run("relative", func(t *testing.T) {
		root := t.TempDir()
		rel := filepath.Join("etc", "server", "config.json")
		loaded := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(loaded), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(loaded, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Chdir(root)
		assertSavedAwayFromWorkdir(t, rel, root, next)
	})
}

func assertSavedAwayFromWorkdir(t *testing.T, openPath, work, next string) {
	t.Helper()
	cat, err := Open(openPath, newDialer(t).dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)
	ch := cat.Config().Streams["s"].Channels["0"]
	ch.URL = next
	if err := cat.PutChannel("s", "0", ch); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(work, "config.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote config.json into the process directory")
	}
	saved, err := os.ReadFile(openPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(saved), `\u0026`) || !strings.Contains(string(saved), "channel=7&subtype=0") {
		t.Fatalf("loaded path was not updated intact: %s", saved)
	}
}

func TestOpenWritesOriginalFileAfterChdir(t *testing.T) {
	root := t.TempDir()
	rel := filepath.Join("etc", "server", "config.json")
	loaded := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(loaded), 0o755); err != nil {
		t.Fatal(err)
	}
	body := `{"streams":{"s":{"channels":{"0":{"url":"rtsp://127.0.0.1/a","on_demand":true}}}}}`
	if err := os.WriteFile(loaded, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	cat, err := Open(rel, newDialer(t).dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)

	other := t.TempDir()
	t.Chdir(other)
	if err := cat.PutStream("s", "after-chdir"); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "after-chdir") {
		t.Fatalf("original file was not updated: %s", saved)
	}
	if _, err := os.Stat(filepath.Join(other, rel)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote relative to the new directory")
	}
}

func TestWriteKeepsPrivateMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := []byte(`{"streams":{"s":{"channels":{"0":{"url":"rtsp://127.0.0.1/a","on_demand":true}}}}}`)
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	cat, err := Open(path, newDialer(t).dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)
	if err := cat.PutStream("s", "renamed"); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %#o", st.Mode().Perm())
	}
}

func TestPutChannelPersistsOverride(t *testing.T) {
	d := newDialer(t)
	cat, path := openBody(t, `{
		"channel_defaults": {"audio": true, "udp": true},
		"streams": {"s": {"channels": {"0": {"url": "rtsp://127.0.0.1/a", "on_demand": true}}}}
	}`, d.dial)
	ch := cat.Config().Streams["s"].Channels["0"]
	ch.Audio = false
	ch.UDP = false
	if err := cat.PutChannel("s", "0", ch); err != nil {
		t.Fatal(err)
	}
	got, _, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	stored := got.Streams["s"].Channels["0"]
	if stored.Audio || stored.UDP || !got.ChannelDefaults.Audio || !got.ChannelDefaults.UDP {
		t.Fatalf("stored %+v defaults %+v", stored, got.ChannelDefaults)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"audio": false`) || !strings.Contains(string(raw), `"udp": false`) {
		t.Fatalf("explicit false missing: %s", raw)
	}
}

func TestClosedRejectsEdits(t *testing.T) {
	cat, _ := openBody(t, `{"streams":{"s":{"channels":{"a":{"url":"rtsp://127.0.0.1/a","on_demand":true}}}}}`, newDialer(t).dial)
	cat.Close()
	if err := cat.PutStream("", "x"); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed %v", err)
	}
	if err := cat.PutStream("s", "n"); !errors.Is(err, ErrClosed) {
		t.Fatalf("put %v", err)
	}
	if err := cat.DeleteStream("missing"); !errors.Is(err, ErrClosed) {
		t.Fatalf("delete %v", err)
	}
	cat.Close()
}

func TestMissingIDs(t *testing.T) {
	cat, _ := openBody(t, `{"streams":{"s":{"channels":{"a":{"url":"rtsp://127.0.0.1/a","on_demand":true}}}}}`, newDialer(t).dial)
	if err := cat.PutStream("", "n"); !errors.Is(err, ErrEmptyID) {
		t.Fatalf("empty stream %v", err)
	}
	if err := cat.PutChannel("s", "", config.Channel{}); !errors.Is(err, ErrEmptyID) {
		t.Fatalf("empty channel %v", err)
	}
	if err := cat.PutChannel("missing", "a", config.Channel{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("stream %v", err)
	}
	if err := cat.DeleteChannel("s", "nope"); !errors.Is(err, ErrChannelNotFound) {
		t.Fatalf("channel %v", err)
	}
	if err := cat.DeleteStream("missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete %v", err)
	}
}

func TestOpenMissingFile(t *testing.T) {
	_, err := Open(filepath.Join(t.TempDir(), "missing.json"), nil)
	if err == nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err %v", err)
	}
}

func TestNilDialer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := `{"streams":{"s":{"channels":{"a":{"url":"rtsp://127.0.0.1/a","on_demand":true}}}}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)
	if _, ok := cat.Relay("s", "a"); !ok {
		t.Fatal("relay")
	}
}

func TestDeleteStreamWaits(t *testing.T) {
	d := newDialer(t)
	cat, _ := openBody(t, `{
		"streams": {
			"s": {"channels": {"a": {"url": "rtsp://127.0.0.1/a", "audio": true}}},
			"t": {"channels": {"b": {"url": "rtsp://127.0.0.1/b", "audio": true}}}
		}
	}`, d.dial)
	eventually(t, "dials", func() bool { return d.count() == 2 })
	before := d.sources()
	if err := cat.DeleteStream("s"); err != nil {
		t.Fatal(err)
	}
	if _, ok := cat.Config().Streams["s"]; ok {
		t.Fatal("stream remains")
	}
	if _, ok := cat.Relay("s", "a"); ok {
		t.Fatal("hub remains")
	}
	if !closedCount(before, 1) {
		t.Fatal("delete stream did not close its source")
	}
	if _, ok := cat.Relay("t", "b"); !ok {
		t.Fatal("other stream stopped")
	}
}

func TestCloseStopsRetry(t *testing.T) {
	d := &memDialer{err: errors.New("down")}
	cat, _ := openBody(t, `{"streams":{"s":{"channels":{"a":{"url":"rtsp://127.0.0.1/a"}}}}}`, d.dial)
	eventually(t, "first dial", func() bool { return d.count() >= 1 })
	done := make(chan struct{})
	go func() {
		cat.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("close did not wait out of the hub")
	}
}

func openBody(t *testing.T, body string, dial relay.Dialer) (*Catalog, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cat, err := Open(path, dial)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cat.Close)
	return cat, path
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func closedCount(sources []*memSource, want int) bool {
	n := 0
	for _, src := range sources {
		if src.closed.Load() {
			n++
		}
	}
	return n == want
}

type memSource struct {
	codecs []av.CodecData
	closed atomic.Bool
}

func (s *memSource) Codecs() []av.CodecData     { return slicesClone(s.codecs) }
func (s *memSource) Packets() <-chan *av.Packet { return nil }
func (s *memSource) Signals() <-chan int        { return nil }
func (s *memSource) Close()                     { s.closed.Store(true) }

func slicesClone(in []av.CodecData) []av.CodecData {
	if in == nil {
		return nil
	}
	return append([]av.CodecData(nil), in...)
}

type memDialer struct {
	mu    sync.Mutex
	cfgs  []relay.Config
	srcs  []*memSource
	codec av.CodecData
	err   error
}

func newDialer(t *testing.T) *memDialer {
	t.Helper()
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	return &memDialer{codec: codec}
}

func (d *memDialer) dial(cfg relay.Config) (relay.Source, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.cfgs = append(d.cfgs, cfg)
	if d.err != nil {
		return nil, d.err
	}
	s := &memSource{codecs: []av.CodecData{d.codec}}
	d.srcs = append(d.srcs, s)
	return s, nil
}

func (d *memDialer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.cfgs)
}

func (d *memDialer) sources() []*memSource {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]*memSource, len(d.srcs))
	copy(out, d.srcs)
	return out
}

func (d *memDialer) last(rawURL string) (relay.Config, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for i := len(d.cfgs) - 1; i >= 0; i-- {
		if d.cfgs[i].URL == rawURL {
			return d.cfgs[i], true
		}
	}
	return relay.Config{}, false
}
