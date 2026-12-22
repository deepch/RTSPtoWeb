// Package streams keeps the streams of config.json, each with numbered
// channels, and runs every channel as its own vdk av/relay Hub.
//
// The use of relay (NewHub, Hub.Add, Stream.Codecs, Stream.Subscribe) is
// taken from RTSPtoWebRTC main.go and internal/server (github.com/deepch/
// RTSPtoWebRTC 46e6452), and the status fields from vdk example/rtsp-monitor.
// The adaptation is the model "stream → channels": relay.Hub cannot remove
// or replace a stream, so each channel gets a Hub with its own context.
// Cancelling that context stops one channel and leaves the others running;
// vdk is not changed. Connecting, reconnecting, on_demand and the GOP cache
// are relay's.
package streams

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"

	"github.com/deepch/vdk/av/relay"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/source"
)

// Errors returned by the registry.
var (
	ErrStreamNotFound  = errors.New("stream not found")
	ErrStreamExists    = errors.New("stream already exists")
	ErrChannelNotFound = errors.New("channel not found")
	ErrChannelExists   = errors.New("channel already exists")
	// ErrStopped is returned by a channel that was deleted, edited or shut
	// down; the caller looks the channel up again.
	ErrStopped = errors.New("channel stopped")
)

// Options tune the registry.
type Options struct {
	// Relay is used for every channel's Hub. Dial defaults to source.Dial,
	// Logf to slog at info level.
	Relay relay.Options
	// Defaults are channel_defaults, applied with config.Config.Effective.
	Defaults *config.Channel
	// Output, when set, runs on its own goroutine for every channel that
	// starts and must return once the channel's Done is closed; Wait waits
	// for it. The RTMP push of internal/push runs here.
	Output func(*Channel)
}

// Registry holds the streams. It is safe for concurrent use.
type Registry struct {
	ctx  context.Context
	opts Options

	mu      sync.Mutex
	streams map[string]*stream
	wg      sync.WaitGroup // one per channel ever started
}

type stream struct {
	cfg      config.Stream // as configured, without channel_defaults
	channels map[string]*Channel
}

// New creates an empty registry. Every channel stops when ctx is cancelled.
func New(ctx context.Context, opts Options) *Registry {
	if opts.Relay.Dial == nil {
		opts.Relay.Dial = source.Dial
	}
	if opts.Relay.Logf == nil {
		opts.Relay.Logf = func(format string, args ...any) { slog.Info(fmt.Sprintf(format, args...)) }
	}
	return &Registry{ctx: ctx, opts: opts, streams: map[string]*stream{}}
}

// Wait blocks until the workers of all stopped channels have exited.
// Cancel the registry context first to wait for all of them.
func (r *Registry) Wait() { r.wg.Wait() }

// Streams returns a copy of the configured streams, as they are saved to
// config.json.
func (r *Registry) Streams() map[string]config.Stream {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]config.Stream, len(r.streams))
	for id, s := range r.streams {
		out[id] = cloneStream(s.cfg)
	}
	return out
}

// Stream returns one configured stream.
func (r *Registry) Stream(id string) (config.Stream, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[id]
	if !ok {
		return config.Stream{}, false
	}
	return cloneStream(s.cfg), true
}

// Channel returns a running channel.
func (r *Registry) Channel(streamID, channelID string) (*Channel, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[streamID]
	if !ok {
		return nil, ErrStreamNotFound
	}
	c, ok := s.channels[channelID]
	if !ok {
		return nil, ErrChannelNotFound
	}
	return c, nil
}

// Channels returns the channel ids of a stream, sorted.
func (r *Registry) Channels(streamID string) ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[streamID]
	if !ok {
		return nil, ErrStreamNotFound
	}
	return slices.Sorted(maps.Keys(s.channels)), nil
}

// AddStream adds a stream and starts its channels.
func (r *Registry) AddStream(id string, cfg config.Stream) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.streams[id]; ok {
		return fmt.Errorf("%w: %q", ErrStreamExists, id)
	}
	r.streams[id] = r.startStream(id, cfg)
	return nil
}

// EditStream replaces a stream as a whole, as master does: all its old
// channels stop and the new ones start.
func (r *Registry) EditStream(id string, cfg config.Stream) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	old, ok := r.streams[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrStreamNotFound, id)
	}
	stopAll(old)
	r.streams[id] = r.startStream(id, cfg)
	return nil
}

// DeleteStream stops the channels of a stream and removes it.
func (r *Registry) DeleteStream(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[id]
	if !ok {
		return fmt.Errorf("%w: %q", ErrStreamNotFound, id)
	}
	stopAll(s)
	delete(r.streams, id)
	return nil
}

// AddChannel adds a channel to a stream and starts it.
func (r *Registry) AddChannel(streamID, channelID string, cfg config.Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[streamID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrStreamNotFound, streamID)
	}
	if _, ok := s.channels[channelID]; ok {
		return fmt.Errorf("%w: %s/%s", ErrChannelExists, streamID, channelID)
	}
	r.setChannel(streamID, s, channelID, cfg)
	return nil
}

// EditChannel replaces one channel and restarts it; the other channels of
// the stream keep running.
func (r *Registry) EditChannel(streamID, channelID string, cfg config.Channel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[streamID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrStreamNotFound, streamID)
	}
	old, ok := s.channels[channelID]
	if !ok {
		return fmt.Errorf("%w: %s/%s", ErrChannelNotFound, streamID, channelID)
	}
	old.stop()
	r.setChannel(streamID, s, channelID, cfg)
	return nil
}

// SetPush replaces the RTMP push targets of a channel. Unlike
// EditChannel the source keeps running; the channel's Output sees the
// change through Channel.Push.
func (r *Registry) SetPush(streamID, channelID string, push []config.Push) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[streamID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrStreamNotFound, streamID)
	}
	c, ok := s.channels[channelID]
	if !ok {
		return fmt.Errorf("%w: %s/%s", ErrChannelNotFound, streamID, channelID)
	}
	sc := cloneStream(s.cfg)
	ch := sc.Channels[channelID]
	ch.Push = slices.Clone(push)
	sc.Channels[channelID] = ch
	s.cfg = sc
	c.setPush(push)
	return nil
}

// DeleteChannel stops one channel and removes it from its stream.
func (r *Registry) DeleteChannel(streamID, channelID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.streams[streamID]
	if !ok {
		return fmt.Errorf("%w: %q", ErrStreamNotFound, streamID)
	}
	c, ok := s.channels[channelID]
	if !ok {
		return fmt.Errorf("%w: %s/%s", ErrChannelNotFound, streamID, channelID)
	}
	c.stop()
	delete(s.channels, channelID)
	cfg := cloneStream(s.cfg)
	delete(cfg.Channels, channelID)
	s.cfg = cfg
	return nil
}

// startStream starts the channels of cfg. Caller holds r.mu.
func (r *Registry) startStream(id string, cfg config.Stream) *stream {
	s := &stream{cfg: cloneStream(cfg), channels: map[string]*Channel{}}
	for n, ch := range s.cfg.Channels {
		s.channels[n] = r.startChannel(id, n, ch)
	}
	return s
}

// setChannel starts a channel and records its config. Caller holds r.mu.
func (r *Registry) setChannel(streamID string, s *stream, channelID string, cfg config.Channel) {
	cfg = cloneChannel(cfg)
	s.channels[channelID] = r.startChannel(streamID, channelID, cfg)
	sc := cloneStream(s.cfg)
	if sc.Channels == nil {
		sc.Channels = map[string]config.Channel{}
	}
	sc.Channels[channelID] = cfg
	s.cfg = sc
}

func (r *Registry) startChannel(streamID, channelID string, cfg config.Channel) *Channel {
	eff := (&config.Config{ChannelDefaults: r.opts.Defaults}).Effective(cfg)
	c := newChannel(r.ctx, r.opts, streamID, channelID, eff)
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		<-c.Done()
		c.hub.Wait()
	}()
	if r.opts.Output != nil {
		r.wg.Add(1)
		go func() {
			defer r.wg.Done()
			r.opts.Output(c)
		}()
	}
	return c
}

func stopAll(s *stream) {
	for _, c := range s.channels {
		c.stop()
	}
}

// cloneStream copies the channel map and the push lists so callers cannot
// change the registry's config.
func cloneStream(s config.Stream) config.Stream {
	s.Channels = maps.Clone(s.Channels)
	for n, ch := range s.Channels {
		s.Channels[n] = cloneChannel(ch)
	}
	return s
}

func cloneChannel(ch config.Channel) config.Channel {
	if ch.ONVIF != nil {
		device := *ch.ONVIF
		ch.ONVIF = &device
	}
	ch.Push = slices.Clone(ch.Push)
	return ch
}
