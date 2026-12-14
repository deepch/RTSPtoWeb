package server

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
)

// mseFixture is a short clip split into whole frames, as the relay delivers
// them: video track 0, audio track 1.
type mseFixture struct {
	codecs  []av.CodecData
	packets []av.Packet // interleaved by time
}

// mseLoadVideo reads an Annex B file with one AUD per frame (25 fps).
func mseLoadVideo(t testing.TB, file string, h265 bool) (av.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "mse", file))
	if err != nil {
		t.Fatal(err)
	}
	nalus, _ := h264parser.SplitNALUs(raw)
	var params [3][]byte
	var pkts []av.Packet
	var au [][]byte
	key := false
	flush := func() {
		if len(au) == 0 {
			return
		}
		var b []byte
		for _, n := range au {
			b = append(b, 0, 0, 0, 1)
			b = append(b, n...)
		}
		pkts = append(pkts, av.Packet{IsKeyFrame: key, Data: b, Time: time.Duration(len(pkts)) * 40 * time.Millisecond, Duration: 40 * time.Millisecond})
		au, key = nil, false
	}
	for _, n := range nalus {
		if h265 {
			switch typ := (n[0] >> 1) & 0x3f; {
			case typ == h265parser.NAL_UNIT_ACCESS_UNIT_DELIMITER:
				flush()
			case typ >= 32 && typ <= 34:
				params[typ-32] = n
			case typ < 32:
				key = key || (typ >= 16 && typ <= 21)
				au = append(au, n)
			}
			continue
		}
		switch typ := n[0] & 0x1f; typ {
		case 9:
			flush()
		case 7:
			params[0] = n
		case 8:
			params[1] = n
		case 1, 5:
			key = key || typ == 5
			au = append(au, n)
		}
	}
	flush()
	var cd av.CodecData
	if h265 {
		cd, err = h265parser.NewCodecDataFromVPSAndSPSAndPPS(params[0], params[1], params[2])
	} else {
		cd, err = h264parser.NewCodecDataFromSPSAndPPS(params[0], params[1])
	}
	if err != nil {
		t.Fatal(err)
	}
	return cd, pkts
}

func mseLoadAAC(t testing.TB) (av.CodecData, []av.Packet) {
	t.Helper()
	raw, err := os.ReadFile("testdata/mse/test.aac")
	if err != nil {
		t.Fatal(err)
	}
	var cd aacparser.CodecData
	var pkts []av.Packet
	samples := 0
	for len(raw) > 0 {
		cfg, hdr, flen, n, err := aacparser.ParseADTSHeader(raw)
		if err != nil {
			t.Fatal(err)
		}
		if cd.ConfigBytes == nil {
			if cd, err = aacparser.NewCodecDataFromMPEG4AudioConfig(cfg); err != nil {
				t.Fatal(err)
			}
		}
		pkts = append(pkts, av.Packet{Idx: 1, Data: raw[hdr:flen], Time: time.Duration(samples) * time.Second / time.Duration(cd.SampleRate())})
		samples += n
		raw = raw[flen:]
	}
	return cd, pkts
}

func mseLoadFixture(t testing.TB, h265 bool) mseFixture {
	file := "test.h264"
	if h265 {
		file = "test.h265"
	}
	v, vp := mseLoadVideo(t, file, h265)
	a, ap := mseLoadAAC(t)
	f := mseFixture{codecs: []av.CodecData{v, a}}
	for len(vp) > 0 || len(ap) > 0 {
		if len(ap) > 0 && (len(vp) == 0 || ap[0].Time < vp[0].Time) {
			f.packets, ap = append(f.packets, ap[0]), ap[1:]
		} else {
			f.packets, vp = append(f.packets, vp[0]), vp[1:]
		}
	}
	return f
}

// mseFakeViewer hands out packets from a channel.
type mseFakeViewer struct {
	ch     chan av.Packet
	once   sync.Once
	closed chan struct{}

	mu     sync.Mutex
	codecs []av.CodecData
	gen    uint64
}

func mseNewViewer(codecs []av.CodecData) *mseFakeViewer {
	return &mseFakeViewer{ch: make(chan av.Packet, 512), closed: make(chan struct{}), codecs: codecs}
}
func (v *mseFakeViewer) Packets() <-chan av.Packet { return v.ch }
func (v *mseFakeViewer) Close()                    { v.once.Do(func() { close(v.closed) }) }
func (v *mseFakeViewer) Codecs() ([]av.CodecData, uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.codecs, v.gen
}
func (v *mseFakeViewer) set(c []av.CodecData) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.codecs = c
	v.gen++
}

// mseRecorder is a fake Conn.
type mseRecorder struct {
	mu   sync.Mutex
	msgs [][]byte
	err  error
}

func (r *mseRecorder) Write(_ context.Context, msg []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return r.err
	}
	r.msgs = append(r.msgs, bytes.Clone(msg))
	return nil
}

func (r *mseRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.msgs)
}

func TestMSETracks(t *testing.T) {
	f := mseLoadFixture(t, false)
	h265 := mseLoadFixture(t, true).codecs[0]
	v, a := f.codecs[0], f.codecs[1]
	opus := codec.NewOpusCodecData(48000, av.CH_STEREO)
	for _, tc := range []struct {
		name   string
		codecs []av.CodecData
		keep   []int
		mime   string
	}{
		{"h264+aac", []av.CodecData{v, a}, []int{0, 1}, v.(h264parser.CodecData).Tag() + ",mp4a.40.2"},
		{"h265", []av.CodecData{h265}, []int{0}, "hvc1.1.6.L"},
		{"g711 dropped", []av.CodecData{v, codec.NewPCMAlawCodecData()}, []int{0}, "avc1."},
		{"opus", []av.CodecData{v, opus}, []int{0, 1}, ",opus"},
		{"first audio only", []av.CodecData{a, v, opus}, []int{0, 1}, "mp4a.40.2,avc1."},
		{"audio only", []av.CodecData{a}, nil, ""},
		{"nil codec", []av.CodecData{nil, v}, []int{1}, "avc1."},
	} {
		keep, out, mime := mseTracks(tc.codecs)
		if len(keep) != len(tc.keep) || len(out) != len(keep) || !strings.Contains(mime, tc.mime) {
			t.Errorf("%s: keep %v, mime %q", tc.name, keep, mime)
			continue
		}
		for i := range keep {
			if keep[i] != tc.keep[i] {
				t.Errorf("%s: keep %v, want %v", tc.name, keep, tc.keep)
			}
		}
	}
}

// mseServeAll runs mseServe over the mseFixture and returns the messages.
func mseServeAll(t *testing.T, f mseFixture, packets []av.Packet) ([][]byte, error) {
	t.Helper()
	v := mseNewViewer(f.codecs)
	for _, p := range packets {
		v.ch <- p
	}
	rec := &mseRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- mseServe(ctx, rec, v, f.codecs, 200*time.Millisecond, nil) }()
	err := <-errc
	return rec.msgs, err
}

// mseProbe checks with ffprobe and ffmpeg that the stream decodes.
func mseProbe(t *testing.T, msgs [][]byte, want ...string) {
	t.Helper()
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not installed")
	}
	name := filepath.Join(t.TempDir(), "out.mp4")
	if err := os.WriteFile(name, bytes.Join(msgs[1:], nil), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,codec_tag_string", "-of", "csv=p=0", name).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe: %v\n%s", err, out)
	}
	for _, w := range want {
		if !strings.Contains(string(out), w) {
			t.Errorf("ffprobe: no %q in\n%s", w, out)
		}
	}
	dec, err := exec.Command("ffmpeg", "-v", "error", "-i", name, "-f", "null", "-").CombinedOutput()
	if err != nil || len(bytes.TrimSpace(dec)) > 0 {
		t.Fatalf("decode: %v\n%s", err, dec)
	}
}

func TestMSEServeH264AAC(t *testing.T) {
	f := mseLoadFixture(t, false)
	msgs, err := mseServeAll(t, f, f.packets)
	if !errors.Is(err, errMSENoVideo) {
		t.Fatalf("Serve = %v", err)
	}
	if len(msgs) < 3 || msgs[0][0] != mseMsgCodecs || !strings.HasPrefix(string(msgs[0][1:]), "avc1.") {
		t.Fatalf("first message %q", msgs[0])
	}
	if string(msgs[1][4:8]) != "ftyp" {
		t.Fatalf("second message is not an init segment: %q", msgs[1][:8])
	}
	// one fragment per video frame, the newest is kept back
	if frags := len(msgs) - 2; frags != 11 {
		t.Errorf("%d fragments, want 11", frags)
	}
	mseProbe(t, msgs, "h264,avc1", "aac,mp4a")
}

func TestMSEServeH265(t *testing.T) {
	f := mseLoadFixture(t, true)
	msgs, _ := mseServeAll(t, f, f.packets)
	if len(msgs) < 3 || !strings.HasPrefix(string(msgs[0][1:]), "hvc1.") {
		t.Fatalf("first message %q", msgs[0])
	}
	mseProbe(t, msgs, "hevc,hvc1", "aac,mp4a")
}

func TestMSEServeStartsAtKeyFrame(t *testing.T) {
	f := mseLoadFixture(t, false)
	// drop everything before the second key frame's predecessor
	var pkts []av.Packet
	keys := 0
	for _, p := range f.packets {
		if p.Idx == 0 && p.IsKeyFrame {
			keys++
		}
		if keys == 1 && p.Idx == 0 && !p.IsKeyFrame && len(pkts) == 0 {
			pkts = append(pkts, p) // a P frame first
			continue
		}
		if len(pkts) > 0 {
			pkts = append(pkts, p)
		}
	}
	msgs, _ := mseServeAll(t, f, pkts)
	if len(msgs) < 3 {
		t.Fatalf("%d messages", len(msgs))
	}
	mseProbe(t, msgs, "h264,avc1")
}

func TestMSEServeCodecChange(t *testing.T) {
	f := mseLoadFixture(t, false)
	h265 := mseLoadFixture(t, true).codecs[0]
	v := mseNewViewer(f.codecs)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rec := &mseRecorder{}
	errc := make(chan error, 1)
	go func() { errc <- mseServe(ctx, rec, v, f.codecs, time.Second, nil) }()

	// a reconnect with the same codecs goes on
	v.set([]av.CodecData{f.codecs[0], f.codecs[1]})
	for _, p := range f.packets[:10] {
		v.ch <- p
	}
	select {
	case err := <-errc:
		t.Fatalf("Serve ended after a reconnect with the same codecs: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	// a different codec ends the session
	v.set([]av.CodecData{h265, f.codecs[1]})
	v.ch <- f.packets[10]
	if err := <-errc; !errors.Is(err, errMSECodecsChanged) {
		t.Fatalf("Serve = %v, want errMSECodecsChanged", err)
	}
	select {
	case <-v.closed:
	default:
		t.Fatal("viewer not closed")
	}
}

func TestMSEServeNoVideo(t *testing.T) {
	f := mseLoadFixture(t, false)
	v := mseNewViewer(nil)
	err := mseServe(context.Background(), &mseRecorder{}, v, f.codecs[1:], time.Second, nil)
	if !errors.Is(err, errMSENoTracks) {
		t.Fatalf("Serve = %v", err)
	}
}

func TestMSEServeStopsOnWriteError(t *testing.T) {
	f := mseLoadFixture(t, false)
	v := mseNewViewer(f.codecs)
	rec := &mseRecorder{err: errors.New("broken pipe")}
	if err := mseServe(context.Background(), rec, v, f.codecs, time.Second, nil); err == nil || !strings.Contains(err.Error(), "broken pipe") {
		t.Fatalf("Serve = %v", err)
	}
}

func TestMSEServeStopsOnShutdown(t *testing.T) {
	f := mseLoadFixture(t, false)
	v := mseNewViewer(f.codecs)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() { errc <- mseServe(ctx, &mseRecorder{}, v, f.codecs, time.Minute, nil) }()
	cancel()
	if err := <-errc; !errors.Is(err, context.Canceled) {
		t.Fatalf("Serve = %v", err)
	}
}

func TestMSEServeDropsTimeGoingBack(t *testing.T) {
	f := mseLoadFixture(t, false)
	pkts := append([]av.Packet(nil), f.packets...)
	// a duplicate of an earlier frame in the middle
	pkts = append(pkts[:15:15], append([]av.Packet{pkts[3]}, pkts[15:]...)...)
	msgs, _ := mseServeAll(t, f, pkts)
	mseProbe(t, msgs, "h264,avc1")
}

// TestMSEServeCodecsFromViewer: codecs that changed between the codec wait
// and Subscribe go out in the init segment; a later change ends the session.
func TestMSEServeCodecsFromViewer(t *testing.T) {
	h264 := mseLoadFixture(t, false)
	h265 := mseLoadFixture(t, true)
	v := mseNewViewer(h264.codecs)
	v.set(h265.codecs) // the camera changed before the viewer subscribed
	rec := &mseRecorder{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- mseServe(ctx, rec, v, h264.codecs, time.Second, nil) }()
	deadline := time.Now().Add(3 * time.Second)
	for rec.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	rec.mu.Lock()
	first := string(rec.msgs[0][1:])
	rec.mu.Unlock()
	if !strings.HasPrefix(first, "hvc1.") {
		t.Fatalf("codecs message %q, want the viewer's H.265", first)
	}
	// Going back to H.264 is a real change.
	v.set(h264.codecs)
	v.ch <- h265.packets[0]
	if err := <-errc; !errors.Is(err, errMSECodecsChanged) {
		t.Fatalf("mseServe = %v, want errMSECodecsChanged", err)
	}
}
