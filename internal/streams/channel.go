package streams

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/source"
)

// Channel is one running channel: its own relay.Hub with one relay.Stream,
// stopped by cancelling its context.
type Channel struct {
	stream, id string
	cfg        config.Channel // with channel_defaults applied

	ctx    context.Context
	cancel context.CancelFunc
	hub    *relay.Hub
	relay  *relay.Stream

	startup sync.RWMutex

	meter     meter
	mu        sync.Mutex
	codecs    []av.CodecData // of the connected source, nil when it is not
	lastErr   error
	lastErrAt time.Time
	pushed    chan struct{} // closed when cfg.Push changes, see Push
}

// Status is what is known about a channel without waking an on-demand
// source. The fields follow example/rtsp-monitor (up, error, codecs,
// bitrate) and relay.Stream (Running, Viewers, Bitrate).
type Status struct {
	OnDemand bool `json:"on_demand"`
	// Running is true while the source is connected or connecting.
	Running bool `json:"running"`
	Viewers int  `json:"viewers"`
	// Bitrate is the source payload rate in bit/s (relay.Stream.Bitrate).
	Bitrate int64 `json:"bitrate"`
	// Codecs are "H264 1920x1080", "AAC" and so on, as in rtsp-monitor.
	Codecs      []string  `json:"codecs,omitempty"`
	LastError   string    `json:"last_error,omitempty"`
	LastErrorAt time.Time `json:"last_error_at,omitzero"`
}

func newChannel(parent context.Context, opts Options, stream, id string, cfg config.Channel) *Channel {
	ctx, cancel := context.WithCancel(parent)
	cfg.Push = slices.Clone(cfg.Push)
	c := &Channel{stream: stream, id: id, cfg: cfg, ctx: ctx, cancel: cancel, pushed: make(chan struct{})}
	ro := opts.Relay
	if cfg.RetrySeconds > 0 {
		ro.RetryDelay = time.Duration(cfg.RetrySeconds) * time.Second
	}
	if cfg.PacketTimeoutSeconds > 0 {
		ro.PacketTimeout = time.Duration(cfg.PacketTimeoutSeconds) * time.Second
	}
	dial := ro.Dial
	if dial == nil {
		dial = source.Dial
		if scheme := source.Scheme(cfg.URL); scheme == "rtsp" || scheme == "rtsps" {
			dial = source.RTSPDialer(time.Duration(cfg.RTSPSetupSeconds)*time.Second, time.Duration(cfg.RTSPKeepAliveSeconds)*time.Second, cfg.RTSPDescribeWildcard)
		}
	}
	ro.Dial = func(rc relay.Config) (relay.Source, error) {
		begin := time.Now()
		src, err := dial(rc)
		if err != nil {
			c.setError(err)
			return nil, err
		}
		c.mu.Lock()
		if c.lastErr != nil {
			c.meter.Reconnects++
		}
		c.meter.DialMS = time.Since(begin).Milliseconds()
		c.meter.since = time.Now()
		c.meter.start = c.meter.since
		c.mu.Unlock()
		return &trackedSource{Source: src, ch: c, done: make(chan struct{})}, nil
	}
	logf := ro.Logf
	ro.Logf = func(format string, args ...any) {
		// relay logs session errors as an argument ("stream %q: %v").
		for _, a := range args {
			if err, ok := a.(error); ok {
				c.setError(err)
			}
		}
		logf(format, args...)
	}
	name := stream + "/" + id
	c.hub = relay.NewHub(ctx, ro)
	// Add fails only for a duplicate name, and this hub is new.
	_ = c.hub.Add(name, relay.Config{
		URL:          cfg.URL,
		OnDemand:     cfg.OnDemand,
		DisableAudio: cfg.DisableAudio,
		Debug:        cfg.Debug,
		UDP:          cfg.UDP,
		InsecureTLS:  cfg.InsecureTLS,
		MaxViewers:   cfg.MaxViewers,
	})
	c.relay, _ = c.hub.Get(name)
	return c
}

// Stream returns the id of the stream the channel belongs to.
func (c *Channel) Stream() string { return c.stream }

// ID returns the channel id, "0", "1" and so on.
func (c *Channel) ID() string { return c.id }

// Config returns the channel settings with channel_defaults applied.
func (c *Channel) Config() config.Channel {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cloneChannel(c.cfg)
}

// Push returns the RTMP push targets and a channel that is closed when
// they change (Registry.SetPush). They change without a restart of the
// source, so viewers stay connected.
func (c *Channel) Push() ([]config.Push, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.cfg.Push), c.pushed
}

func (c *Channel) setPush(push []config.Push) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.Push = slices.Clone(push)
	close(c.pushed)
	c.pushed = make(chan struct{})
}

// Done is closed when the channel stops: it was deleted, edited or the
// registry shut down. Viewer.Packets is never closed, so a viewer selects
// on Done as well.
func (c *Channel) Done() <-chan struct{} { return c.ctx.Done() }

// wait drains calls that passed the cancellation check and may still start
// the first relay worker. After Done, new callers never enter the relay.
func (c *Channel) wait() {
	<-c.Done()
	c.startup.Lock()
	c.startup.Unlock()
	c.hub.Wait()
}

// Codecs starts an on-demand source if needed and waits for its codecs
// (relay.Stream.Codecs). It fails with ErrStopped once the channel stopped.
func (c *Channel) Codecs(ctx context.Context) ([]av.CodecData, error) {
	c.startup.RLock()
	defer c.startup.RUnlock()
	if c.ctx.Err() != nil {
		return nil, ErrStopped
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	codecs, err := c.relay.Codecs(ctx)
	if err != nil && c.ctx.Err() != nil {
		return nil, ErrStopped
	}
	return codecs, err
}

// Subscribe adds a viewer (relay.Stream.Subscribe). The caller reads
// Packets until Done is closed and then calls Close.
func (c *Channel) Subscribe() (*relay.Viewer, error) {
	c.startup.RLock()
	defer c.startup.RUnlock()
	if c.ctx.Err() != nil {
		return nil, ErrStopped
	}
	return c.relay.Subscribe(), nil
}

// Status reports the channel state. It does not start an on-demand source.
func (c *Channel) Status() Status {
	st := Status{
		OnDemand: c.cfg.OnDemand,
		Running:  c.relay.Running() && c.ctx.Err() == nil,
		Viewers:  c.relay.Viewers(),
		Bitrate:  c.relay.Bitrate(),
	}
	c.mu.Lock()
	codecs := c.codecs
	if c.lastErr != nil {
		st.LastError, st.LastErrorAt = c.lastErr.Error(), c.lastErrAt
	}
	c.mu.Unlock()
	for _, cd := range codecs {
		if v, ok := cd.(av.VideoCodecData); ok {
			st.Codecs = append(st.Codecs, fmt.Sprintf("%v %dx%d", v.Type(), v.Width(), v.Height()))
		} else if cd != nil {
			st.Codecs = append(st.Codecs, cd.Type().String())
		}
	}
	return st
}

// stop cancels the channel; its worker exits once a pending dial returns.
func (c *Channel) stop() { c.cancel() }

func (c *Channel) setError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastErr == nil || c.lastErr.Error() != err.Error() || time.Since(c.lastErrAt) > time.Second {
		c.meter.Errors++
	}
	c.lastErr, c.lastErrAt = err, time.Now()
}

// setCodecs keeps the codecs relay reads from the source. Like relay, a
// source with usable codecs clears the last error.
func (c *Channel) setCodecs(codecs []av.CodecData) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.codecs = slices.Clone(codecs)
	if relay.Ready(codecs) {
		c.lastErr, c.lastErrAt = nil, time.Time{}
	}
}

// trackedSource records the codecs relay asks for (at connect and on
// SignalCodecUpdate), so Status lists them without Stream.Codecs, which
// would start an on-demand source and keep it alive.
type trackedSource struct {
	relay.Source
	once    sync.Once
	stopped chan struct{}
	out     chan *av.Packet
	done    chan struct{}
	ch      *Channel
}

func (s *trackedSource) Codecs() []av.CodecData {
	codecs := s.Source.Codecs()
	s.ch.setCodecs(codecs)
	return codecs
}

// Bitrate passes the session bitrate through to relay.Stream.Bitrate.
func (s *trackedSource) Bitrate() int64 {
	if b, ok := s.Source.(interface{ Bitrate() int64 }); ok {
		return b.Bitrate()
	}
	return 0
}

func (s *trackedSource) Close() {
	close(s.done)
	if s.stopped != nil {
		<-s.stopped
	}
	s.ch.mu.Lock()
	m := s.ch.meter
	s.ch.meter = meter{Metrics: Metrics{Errors: m.Errors, Reconnects: m.Reconnects}}
	s.ch.codecs = nil
	s.ch.mu.Unlock()
	s.Source.Close()
}
