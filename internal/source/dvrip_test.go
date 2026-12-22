package source

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	vdkdvrip "github.com/deepch/vdk/format/dvrip"
)

// fakeDVRIP stands in for the vdk client: ReadPacket returns what the test
// sends on reads, Streams the current codecs.
type fakeDVRIP struct {
	mu     sync.Mutex
	codecs []av.CodecData
	reads  chan fakeRead
	closed chan struct{}
	once   sync.Once
}

type fakeRead struct {
	pkt av.Packet
	err error
}

func newFakeDVRIP(codecs ...av.CodecData) *fakeDVRIP {
	return &fakeDVRIP{codecs: codecs, reads: make(chan fakeRead), closed: make(chan struct{})}
}

func (f *fakeDVRIP) Streams() ([]av.CodecData, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.codecs, nil
}

func (f *fakeDVRIP) setCodecs(codecs ...av.CodecData) {
	f.mu.Lock()
	f.codecs = codecs
	f.mu.Unlock()
}

func (f *fakeDVRIP) ReadPacket() (av.Packet, error) {
	select {
	case r := <-f.reads:
		return r.pkt, r.err
	case <-f.closed:
		return av.Packet{}, net.ErrClosed
	}
}

func (f *fakeDVRIP) Close() error {
	f.once.Do(func() { close(f.closed) })
	return nil
}

// useFakeDVRIP makes DialDVRIP return fake and records the options.
func useFakeDVRIP(t *testing.T, fake *fakeDVRIP) *vdkdvrip.Options {
	t.Helper()
	saved := dvripDial
	t.Cleanup(func() { dvripDial = saved })
	var opts vdkdvrip.Options
	dvripDial = func(_ context.Context, _ string, o vdkdvrip.Options) (av.DemuxCloser, error) {
		opts = o
		return fake, nil
	}
	return &opts
}

func TestCheckDVRIPURL(t *testing.T) {
	for _, raw := range []string{"", "rtsp://cam/Main", "http://cam/Main", "dvrip:///Main", "://nope"} {
		if err := checkDVRIPURL(raw); err == nil {
			t.Errorf("%q accepted", raw)
		}
	}
	for _, raw := range []string{"dvrip://user:secret@192.168.1.10/Main", "dvrip://192.168.1.10:34567/Extra1?channel=1"} {
		if err := checkDVRIPURL(raw); err != nil {
			t.Errorf("%q: %v", raw, err)
		}
	}
}

func TestDialDVRIPRejectsOtherSchemes(t *testing.T) {
	_, err := DialDVRIP(relay.Config{URL: "rtsp://user:s3cret@127.0.0.1/stream"})
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v", err)
	}
}

func TestDialDVRIPConnectionRefusedRedactsPassword(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	_, err = DialDVRIP(relay.Config{URL: "dvrip://user:s3cret@" + addr + "/Main"})
	if err == nil {
		t.Fatal("dial to a closed port succeeded")
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("password leaked: %v", err)
	}
}

func TestDialDVRIPSession(t *testing.T) {
	fake := newFakeDVRIP(h264(t))
	opts := useFakeDVRIP(t, fake)
	src, err := Dial(relay.Config{URL: "dvrip://admin:@cam/Main", DisableAudio: true})
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	if !opts.DisableAudio || opts.DialTimeout != dvripDialTimeout || opts.Timeout != dvripTimeout {
		t.Errorf("options = %+v", *opts)
	}
	if got := src.Codecs(); len(got) != 1 || got[0].Type() != av.H264 {
		t.Fatalf("codecs = %v", got)
	}

	fake.reads <- fakeRead{pkt: av.Packet{IsKeyFrame: true, Time: 40 * time.Millisecond, Data: []byte{1}}}
	select {
	case p := <-src.Packets():
		if !p.IsKeyFrame || p.Time != 40*time.Millisecond {
			t.Fatalf("packet = %+v", p)
		}
	case <-time.After(time.Second):
		t.Fatal("no packet")
	}

	// A codec change is a codec update, not a stop, and Codecs follows it.
	fake.setCodecs(h264(t), aac(t))
	fake.reads <- fakeRead{err: vdkdvrip.ErrCodecDataChange}
	select {
	case sig := <-src.Signals():
		if sig != relay.SignalCodecUpdate {
			t.Fatalf("signal %d, want codec update", sig)
		}
	case <-time.After(time.Second):
		t.Fatal("no codec update")
	}
	if got := src.Codecs(); len(got) != 2 {
		t.Fatalf("codecs after update = %v", got)
	}

	// The device ends the stream: stop.
	fake.reads <- fakeRead{err: io.EOF}
	select {
	case sig := <-src.Signals():
		if sig != relay.SignalStop {
			t.Fatalf("signal %d, want stop", sig)
		}
	case <-time.After(time.Second):
		t.Fatal("no stop")
	}
}

// Close unblocks a reader waiting for the device.
func TestDialDVRIPClose(t *testing.T) {
	fake := newFakeDVRIP(h264(t))
	useFakeDVRIP(t, fake)
	src, err := DialDVRIP(relay.Config{URL: "dvrip://cam"})
	if err != nil {
		t.Fatal(err)
	}
	src.Close()
	src.Close()
	select {
	case <-fake.closed:
	case <-time.After(time.Second):
		t.Fatal("client not closed")
	}
}

// A dvrip:// channel plays through a relay hub with Dial as its dialer.
func TestDVRIPThroughHub(t *testing.T) {
	fake := newFakeDVRIP(h264(t))
	useFakeDVRIP(t, fake)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := relay.NewHub(ctx, relay.Options{Dial: Dial, RetryDelay: 10 * time.Millisecond, Logf: func(string, ...any) {}})
	defer hub.Wait()
	defer cancel()
	if err := hub.Add("cam/0", relay.Config{URL: "dvrip://admin:@cam/Main"}); err != nil {
		t.Fatal(err)
	}
	st, ok := hub.Get("cam/0")
	if !ok {
		t.Fatal("stream not added")
	}
	wait, done := context.WithTimeout(ctx, 3*time.Second)
	defer done()
	codecs, err := st.Codecs(wait)
	if err != nil || len(codecs) != 1 || codecs[0].Type() != av.H264 {
		t.Fatalf("codecs = %v, %v", codecs, err)
	}
}
