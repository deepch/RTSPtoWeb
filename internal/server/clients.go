package server

import (
	"context"
	"crypto/rand"
	"net/http"
	"sync"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// A viewerSession identifies one transport session, never a person or device.
type viewerSession struct {
	ID      string `json:"id"`
	Stream  string `json:"stream"`
	Channel string `json:"channel"`
	Mode    string `json:"mode"`
	stop    context.CancelFunc
}

type clientSessions struct {
	mu     sync.Mutex
	active map[string]viewerSession
}

func (c *clientSessions) track(ch *streams.Channel, mode string, stop context.CancelFunc) func() {
	id := rand.Text()
	c.mu.Lock()
	if c.active == nil {
		c.active = make(map[string]viewerSession)
	}
	c.active[id] = viewerSession{id, ch.Stream(), ch.ID(), mode, stop}
	c.mu.Unlock()
	return func() {
		c.mu.Lock()
		delete(c.active, id)
		c.mu.Unlock()
	}
}

func (s *Server) listClients(w http.ResponseWriter, _ *http.Request) {
	c := &s.clients
	c.mu.Lock()
	list := make([]viewerSession, 0, len(c.active))
	for _, v := range c.active {
		list = append(list, v)
	}
	c.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	ok(w, list)
}

func (s *Server) endClient(w http.ResponseWriter, r *http.Request) {
	c := &s.clients
	id := r.PathValue("id")
	c.mu.Lock()
	v, found := c.active[id]
	delete(c.active, id)
	c.mu.Unlock()
	if !found {
		fail(w, r, errNotFound)
		return
	}
	v.stop()
	ok(w, success)
}
