package source

import (
	"io"
	"net"
	"testing"
	"time"

	"github.com/deepch/vdk/av/relay"
)

func TestRTSPSetupDeadline(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	// Accept TCP but never reply to OPTIONS.
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err == nil {
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(2 * time.Second))
			var buf [1024]byte
			_, err = c.Read(buf[:])
			if err == nil {
				_, err = io.Copy(io.Discard, c)
			}
		}
		done <- err
	}()
	start := time.Now()
	_, err = RTSPDialer(150*time.Millisecond, 0, false)(relay.Config{URL: "rtsp://" + ln.Addr().String() + "/slow"})
	if err == nil || time.Since(start) < 140*time.Millisecond || time.Since(start) > 2*time.Second {
		t.Fatalf("expected bounded setup failure, got %v after %v", err, time.Since(start))
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
