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

type wsConn struct {
	io.Reader
	io.Writer
}
