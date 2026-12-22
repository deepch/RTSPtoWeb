package push

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/streams"
)

// Manager runs one Pusher per push target of every channel, as RTSPtoRTMP
// main.go runs one per push URL of every stream, and keeps them for the
// API. Run is the streams.Options.Output of the registry, so the pushers
// start with the channel and stop when it is deleted, edited or shut down.
type Manager struct {
	opts Options // Dial, retry and Logf for every Pusher; Audio is per target

	mu       sync.Mutex
	channels map[string]*running // by "stream/channel"
}

// running is the pushers of one channel.
type running struct {
	ch      *streams.Channel
	targets []*target
}

type target struct {
	cfg    config.Push
	p      *Pusher
	cancel context.CancelFunc
	done   chan struct{}
}

// Target is a push target with its state, as the API lists it.
type Target struct {
	Config config.Push
	Status Status
}

// NewManager returns a Manager. opts.Audio is ignored: it is set per target.
func NewManager(opts Options) *Manager {
	return &Manager{opts: opts, channels: map[string]*running{}}
}

// Run publishes c to its push targets until c stops. A change of the
// targets (Registry.SetPush) restarts only the targets that changed.
func (m *Manager) Run(c *streams.Channel) {
	key := c.Stream() + "/" + c.ID()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-c.Done():
			cancel()
		case <-ctx.Done():
		}
	}()

	var cur []*target
	for {
		cfgs, changed := c.Push()
		next := make([]*target, len(cfgs))
		for i, pc := range cfgs {
			// Keep a running pusher whose target did not change.
			if j := slices.IndexFunc(cur, func(t *target) bool { return t != nil && t.cfg == pc }); j >= 0 {
				next[i], cur[j] = cur[j], nil
				continue
			}
			next[i] = m.start(ctx, c, i, pc)
		}
		stopTargets(cur)
		cur = next
		m.set(key, c, cur)

		select {
		case <-ctx.Done():
			stopTargets(cur)
			m.remove(key, c)
			return
		case <-changed:
		}
	}
}

func (m *Manager) start(ctx context.Context, c *streams.Channel, i int, pc config.Push) *target {
	opts := m.opts
	opts.Audio = pc.Audio
	name := fmt.Sprintf("%s/%s #%d", c.Stream(), c.ID(), i)
	tctx, cancel := context.WithCancel(ctx)
	t := &target{cfg: pc, p: New(name, c, pc.URL, opts), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(t.done)
		t.p.Run(tctx)
	}()
	return t
}

// stopTargets cancels the pushers and waits until they have closed their
// connections.
func stopTargets(ts []*target) {
	for _, t := range ts {
		if t != nil {
			t.cancel()
		}
	}
	for _, t := range ts {
		if t != nil {
			<-t.done
		}
	}
}

// set records the pushers of a channel. An edited channel is stopped before
// its successor starts, so a stopped channel never replaces a running one.
func (m *Manager) set(key string, c *streams.Channel, ts []*target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	select {
	case <-c.Done():
		return
	default:
	}
	m.channels[key] = &running{ch: c, targets: slices.Clone(ts)}
}

func (m *Manager) remove(key string, c *streams.Channel) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r, ok := m.channels[key]; ok && r.ch == c {
		delete(m.channels, key)
	}
}

// Targets returns the running push targets of a channel in config order,
// nil when the channel has none or has stopped.
func (m *Manager) Targets(streamID, channelID string) []Target {
	m.mu.Lock()
	r := m.channels[streamID+"/"+channelID]
	m.mu.Unlock()
	if r == nil {
		return nil
	}
	select {
	case <-r.ch.Done():
		return nil // its pushers are closing
	default:
	}
	out := make([]Target, len(r.targets))
	for i, t := range r.targets {
		out[i] = Target{Config: t.cfg, Status: t.p.Status()}
	}
	return out
}
