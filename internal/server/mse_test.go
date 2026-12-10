package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

func TestMSETextInitAndBinaryFMP4(t *testing.T) {
	src := fakeVideo(t, 8, 8)
	errc := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		errc <- WriteMSE(w, r, src)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, br, _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	// Dial returns a reader only when the server already pushed frames into
	// the handshake buffer. Otherwise the connection itself is the reader.
	var rd io.Reader = conn
	if br != nil {
		rd = br
	}
	rw := wsConn{Reader: rd, Writer: conn}

	var sawText, sawInit, sawFragment bool
	for i := 0; i < 6 && !(sawText && sawInit && sawFragment); i++ {
		payload, op, err := wsutil.ReadServerData(rw)
		if err != nil {
			t.Fatal(err)
		}
		switch op {
		case ws.OpText:
			if !bytes.Contains(payload, []byte("avc1.")) {
				t.Fatalf("text init = %q", payload)
			}
			sawText = true
		case ws.OpBinary:
			if bytes.Contains(payload, []byte("ftyp")) && bytes.Contains(payload, []byte("moov")) {
				sawInit = true
			}
			if bytes.Contains(payload, []byte("moof")) {
				sawFragment = true
			}
		default:
			t.Fatalf("opcode %v", op)
		}
	}
	if !sawText || !sawInit || !sawFragment {
		t.Fatalf("text=%v init=%v fragment=%v", sawText, sawInit, sawFragment)
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

func TestMSEForeignIndexStillFragments(t *testing.T) {
	src := fakeVideo(t, 8, 8)
	for i := range src.pkts {
		src.pkts[i].Idx = 1
	}
	errc := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		errc <- WriteMSE(w, r, src)
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, br, _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	var rd io.Reader = conn
	if br != nil {
		rd = br
	}
	rw := wsConn{Reader: rd, Writer: conn}
	var sawMoof bool
	for i := 0; i < 6 && !sawMoof; i++ {
		payload, op, err := wsutil.ReadServerData(rw)
		if err != nil {
			t.Fatal(err)
		}
		if op == ws.OpBinary && bytes.Contains(payload, []byte("moof")) {
			sawMoof = true
		}
	}
	if !sawMoof {
		t.Fatal("foreign idx produced no moof")
	}
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

// One accepted key frame and no later accepted frame must still leave the
// init segment. Two packets with increasing time do not cover this.
func TestMSEKeyFrameWithoutNext(t *testing.T) {
	pkt := videoPackets(1, 1)[0]
	pkt.Duration = 0
	nal := []byte{0x65, 0x88, 0x84}
	// Closed only after moof is observed. The source must not end first.
	release := make(chan struct{})
	released := false
	letGo := func() {
		if !released {
			released = true
			close(release)
		}
	}
	src := &holdSource{done: release, codecs: []av.CodecData{testCodec(t)}, pkts: []av.Packet{pkt}}
	errc := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		errc <- WriteMSE(w, r, src)
	}))
	defer srv.Close()
	defer letGo()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, br, _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	// A client frame that is not read to the end used to close the socket
	// before the fragment was written.
	if err := wsutil.WriteClientText(conn, []byte("x")); err != nil {
		t.Fatal(err)
	}
	var rd io.Reader = conn
	if br != nil {
		rd = br
	}
	rw := wsConn{Reader: rd, Writer: conn}

	var sawText, sawInit, sawFragment bool
	for i := 0; i < 4 && !(sawText && sawInit && sawFragment); i++ {
		payload, op, err := wsutil.ReadServerData(rw)
		if err != nil {
			t.Fatalf("read text=%v init=%v fragment=%v: %v", sawText, sawInit, sawFragment, err)
		}
		switch op {
		case ws.OpText:
			if !bytes.Contains(payload, []byte("avc1.")) {
				t.Fatalf("text init = %q", payload)
			}
			sawText = true
		case ws.OpBinary:
			if bytes.Contains(payload, []byte("ftyp")) && bytes.Contains(payload, []byte("moov")) {
				sawInit = true
				if bytes.Contains(payload, []byte("moof")) || bytes.Contains(payload, []byte("mdat")) {
					t.Fatalf("init already has a fragment, len %d", len(payload))
				}
			} else if bytes.Contains(payload, []byte("moof")) && bytes.Contains(payload, []byte("mdat")) && bytes.Contains(payload, nal) {
				sawFragment = true
			} else {
				t.Fatalf("binary len %d moof %v mdat %v", len(payload), bytes.Contains(payload, []byte("moof")), bytes.Contains(payload, []byte("mdat")))
			}
		default:
			t.Fatalf("opcode %v", op)
		}
	}
	if !sawText || !sawInit || !sawFragment {
		t.Fatalf("text=%v init=%v fragment=%v", sawText, sawInit, sawFragment)
	}
	letGo()
	if err := <-errc; err != nil {
		t.Fatal(err)
	}
}

// holdSource returns pkts and then waits. It does not end the stream, so a
// fragment cannot be flushed by io.EOF.
type holdSource struct {
	done   <-chan struct{}
	codecs []av.CodecData
	pkts   []av.Packet
	n      int
}

func (s *holdSource) Codecs() ([]av.CodecData, error) {
	return s.codecs, nil
}

func (s *holdSource) Next() (av.Packet, error) {
	if s.n < len(s.pkts) {
		pkt := s.pkts[s.n]
		s.n++
		return pkt, nil
	}
	<-s.done
	return av.Packet{}, io.EOF
}

type wsConn struct {
	io.Reader
	io.Writer
}
