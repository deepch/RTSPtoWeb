package server

// viewers.go is acquire and release of RTSPtoWebRTC internal/server/server.go
// (github.com/deepch/RTSPtoWebRTC 46e6452), counted per channel instead of
// per relay.Stream and shared by the players that keep a viewer open
// (WebRTC and MSE); HLS and LL-HLS are not counted.

import (
	"errors"
	"sync"

	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// ErrTooManyViewers is returned when a channel has max_viewers viewers.
var ErrTooManyViewers = errors.New("stream has the maximum number of viewers")

// viewerCount counts the WebRTC and MSE viewers of each channel against
// its max_viewers. The zero value is ready to use.
type viewerCount struct {
	mu sync.Mutex
	n  map[*streams.Channel]int
}

// acquire counts a viewer against the channel's max_viewers and reports
// whether there was room. A player counts from the request on, so a burst
// of requests cannot overshoot the limit; it calls release when the viewer
// leaves.
func (v *viewerCount) acquire(ch *streams.Channel) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.n == nil {
		v.n = map[*streams.Channel]int{}
	}
	if limit := ch.Config().MaxViewers; limit > 0 && v.n[ch] >= limit {
		return false
	}
	v.n[ch]++
	return true
}

// release gives back a viewer taken with acquire.
func (v *viewerCount) release(ch *streams.Channel) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.n[ch]--; v.n[ch] <= 0 {
		delete(v.n, ch)
	}
}
