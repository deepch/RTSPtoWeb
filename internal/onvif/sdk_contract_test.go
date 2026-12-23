//go:build integration

package onvif

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/onvif/onviftest"
	"github.com/deepch/onvif"
)

// blockedProbe discards writes and uses a loopback socket for real read deadlines.
type blockedProbe struct {
	net.PacketConn
	started chan struct{}
	once    sync.Once
}

func (p *blockedProbe) WriteTo(b []byte, _ net.Addr) (int, error) { return len(b), nil }
func (p *blockedProbe) ReadFrom(b []byte) (int, net.Addr, error) {
	p.once.Do(func() { close(p.started) })
	return p.PacketConn.ReadFrom(b)
}

func TestDiscoveryCancelAndReuse(t *testing.T) {
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	p := &blockedProbe{PacketConn: socket, started: make(chan struct{})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := discoverCameras(ctx, p, nil, nil)
		done <- err
	}()
	select {
	case <-p.started:
	case err := <-done:
		t.Fatalf("probe ended before reading: %v", err)
	case <-time.After(time.Second):
		t.Fatal("probe never started")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Error("cancel did not interrupt the pending read")
		socket.SetReadDeadline(time.Now())
		<-done
	}
	// A stale cancellation deadline must not truncate the next exchange.
	start := time.Now()
	_, err = onvif.Discover{}.Probe(t.Context(), p, onvif.DiscoverOptions{Wait: 80 * time.Millisecond})
	if err != nil || time.Since(start) < 60*time.Millisecond {
		t.Fatalf("second probe ended after %s: %v", time.Since(start), err)
	}
}

// A successful reconnect must not bind cached tokens to a new service.
func TestSessionReconnectProfiles(t *testing.T) {
	c, next := onviftest.New(t), onviftest.New(t)
	ctx := t.Context()
	s, base, err := connect(ctx, Credentials{Host: c.Host()}, Options{}, maxProfiles)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first, err := mediaProfiles(ctx, s, base)
	if err != nil || first[0].Token != "main" {
		t.Fatalf("initial profiles %v: %v", first, err)
	}
	next.MainToken = "rotated"
	c.Set(func(c *onviftest.Cam) { c.MediaBase = "http://" + next.Host() })
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := mediaProfiles(ctx, s, base)
	if err != nil || got[0].Token != "rotated" || next.Count("GetProfiles") != 1 {
		t.Fatalf("profiles after reconnect %v: %v", got, err)
	}
}

func TestCanceledProfilesWithWarmCache(t *testing.T) {
	c := onviftest.New(t)
	s, _, err := connect(t.Context(), Credentials{Host: c.Host()}, Options{}, maxProfiles)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Profiles(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for i := range 1000 {
		if _, err := s.Profiles(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("call %d: want context.Canceled, got %v", i, err)
		}
	}
	if calls := c.Count("GetProfiles"); calls != 1 {
		t.Fatalf("GetProfiles called %d times", calls)
	}
}
