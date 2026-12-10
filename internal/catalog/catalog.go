// Package catalog keeps the streams from config.json and runs each channel
// on its own relay hub.
//
// A hub cannot drop a stream, and adding a name twice is an error, so a
// change, a deletion, and a reload cancel that channel's context, wait for
// the hub to finish, and build a new one. There is no hub for the process.
//
// The relay stream name is url.PathEscape(stream) + "/" + url.PathEscape(channel).
// The JSON document and the channel URL keep the stream id and the channel
// id separate.
//
// Open and Reload refuse a file that has any warning. An unknown key is an
// error, not a log line. This package is not called from main.
package catalog

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/config"
	"github.com/deepch/RTSPtoWeb/internal/source"
	"github.com/deepch/vdk/av/relay"
)

// Relay timeouts. The dial limit is not a hub field: source.Dial and
// relay.DialRTSP both stop the TCP dial after 3s.
const (
	retryDelay     = time.Second
	idleTimeout    = 20 * time.Second
	silenceTimeout = 20 * time.Second
	codecTimeout   = 10 * time.Second
)

// Errors from catalog edits.
var (
	ErrClosed          = errors.New("catalog closed")
	ErrNotFound        = errors.New("stream not found")
	ErrChannelNotFound = errors.New("channel not found")
	ErrEmptyID         = errors.New("empty stream or channel id")
	// ErrConfigWarning means the file parsed, but a key is unknown.
	// The catalog does not start on that file.
	ErrConfigWarning = errors.New("config warning")
)

// Catalog is the in-memory config and one relay hub per channel.
// A nil dialer uses source.Dial. Dial must not call back into the catalog.
type Catalog struct {
	path string
	dial relay.Dialer

	mu       sync.Mutex
	cfg      config.Config
	warnings []config.Warning
	root     context.Context
	cancel   context.CancelFunc
	hubs     map[string]map[string]*running
	closed   bool
}

type running struct {
	cancel context.CancelFunc
	hub    *relay.Hub
}

// Open reads path and starts a hub for every channel.
// path is stored absolute, so a later change of directory still writes
// that file. A warning, including an unknown key, is an error and no hub
// is started. Later saves write to path, not to the process working directory.
func Open(path string, dial relay.Dialer) (*Catalog, error) {
	if dial == nil {
		dial = source.Dial
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("catalog: path: %w", err)
	}
	cfg, err := readConfig(abs)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Catalog{
		path:   abs,
		dial:   dial,
		cfg:    cfg,
		root:   ctx,
		cancel: cancel,
		hubs:   map[string]map[string]*running{},
	}
	if err := c.startAll(); err != nil {
		c.stopAll()
		cancel()
		return nil, err
	}
	return c, nil
}

// Close cancels every channel and waits for its hub. It is idempotent.
func (c *Catalog) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	c.cancel()
	c.stopAll()
}

// Config returns a copy of the loaded document.
func (c *Catalog) Config() config.Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cloneConfig(c.cfg)
}

// Warnings returns the warnings from the last successful load.
// A successful load has none: any warning refuses the file.
func (c *Catalog) Warnings() []config.Warning {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]config.Warning(nil), c.warnings...)
}

// Relay returns the channel's relay stream. The name is RelayName.
func (c *Catalog) Relay(streamID, channelID string) (*relay.Stream, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r := c.hubs[streamID][channelID]
	if r == nil {
		return nil, false
	}
	return r.hub.Get(RelayName(streamID, channelID))
}

// RelayName is the stream name passed to the hub.
// The JSON keys stay the raw stream id and channel id.
func RelayName(streamID, channelID string) string {
	return url.PathEscape(streamID) + "/" + url.PathEscape(channelID)
}

// PutStream adds a stream or renames it. Channels and hubs stay as they are.
func (c *Catalog) PutStream(id, name string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.alive(); err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("catalog: %w", ErrEmptyID)
	}
	cfg := cloneConfig(c.cfg)
	if cfg.Streams == nil {
		cfg.Streams = map[string]config.Stream{}
	}
	st := cfg.Streams[id]
	st.Name = name
	if st.Channels == nil {
		st.Channels = map[string]config.Channel{}
	}
	cfg.Streams[id] = st
	if err := c.writeConfig(cfg); err != nil {
		return err
	}
	c.cfg = cfg
	return nil
}

// DeleteStream removes a stream, cancels its channels, and waits for them.
func (c *Catalog) DeleteStream(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.alive(); err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("catalog: %w", ErrEmptyID)
	}
	if _, ok := c.cfg.Streams[id]; !ok {
		return errNotFound(id)
	}
	cfg := cloneConfig(c.cfg)
	delete(cfg.Streams, id)
	if err := c.writeConfig(cfg); err != nil {
		return err
	}
	c.cfg = cfg
	c.stopStream(id)
	return nil
}

// PutChannel stores one channel and replaces its hub.
// ch is the resolved value. A field equal to channel_defaults is omitted
// when the file is written, so a later edit of the defaults still applies
// to a channel that did not override it. config.Load applies the defaults
// before the value reaches memory.
func (c *Catalog) PutChannel(streamID, channelID string, ch config.Channel) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.alive(); err != nil {
		return err
	}
	if err := checkIDs(streamID, channelID); err != nil {
		return err
	}
	cfg := cloneConfig(c.cfg)
	st, ok := cfg.Streams[streamID]
	if !ok {
		return errNotFound(streamID)
	}
	if st.Channels == nil {
		st.Channels = map[string]config.Channel{}
	}
	st.Channels[channelID] = ch
	cfg.Streams[streamID] = st
	if err := c.writeConfig(cfg); err != nil {
		return err
	}
	c.cfg = cfg
	return c.restart(streamID, channelID, ch)
}

// DeleteChannel removes a channel, cancels its hub, and waits for it.
func (c *Catalog) DeleteChannel(streamID, channelID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.alive(); err != nil {
		return err
	}
	if err := checkIDs(streamID, channelID); err != nil {
		return err
	}
	cfg := cloneConfig(c.cfg)
	st, ok := cfg.Streams[streamID]
	if !ok {
		return errNotFound(streamID)
	}
	if _, ok := st.Channels[channelID]; !ok {
		return errNoChannel(streamID, channelID)
	}
	delete(st.Channels, channelID)
	cfg.Streams[streamID] = st
	if err := c.writeConfig(cfg); err != nil {
		return err
	}
	c.cfg = cfg
	c.stop(streamID, channelID)
	return nil
}

// Reload reads the file again. A broken file, or one with a warning, leaves
// the running hubs in place. A good file cancels every channel, waits, and
// starts hubs from the new document.
func (c *Catalog) Reload() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.alive(); err != nil {
		return err
	}
	cfg, err := readConfig(c.path)
	if err != nil {
		return err
	}
	c.stopAll()
	c.cfg = cfg
	c.warnings = nil
	return c.startAll()
}

// Save writes the current document. The bytes are checked with config.Parse
// before they replace the file.
func (c *Catalog) Save() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.alive(); err != nil {
		return err
	}
	return c.writeConfig(c.cfg)
}

func (c *Catalog) alive() error {
	if c.closed {
		return fmt.Errorf("catalog: %w", ErrClosed)
	}
	return nil
}

// readConfig loads path. Any warning is an error, so a typo such as
// http_authen or insecure_skip_verfy does not start the catalog.
func readConfig(path string) (config.Config, error) {
	cfg, warnings, err := config.Load(path)
	if err != nil {
		return config.Config{}, err
	}
	if err := rejectWarnings(warnings); err != nil {
		return config.Config{}, err
	}
	return cfg, nil
}

func rejectWarnings(warnings []config.Warning) error {
	if len(warnings) == 0 {
		return nil
	}
	parts := make([]string, len(warnings))
	for i, w := range warnings {
		parts[i] = w.String()
	}
	return fmt.Errorf("catalog: %s: %w", strings.Join(parts, "; "), ErrConfigWarning)
}

func checkIDs(streamID, channelID string) error {
	if streamID == "" || channelID == "" {
		return fmt.Errorf("catalog: %w", ErrEmptyID)
	}
	return nil
}

func errNotFound(id string) error {
	return fmt.Errorf("catalog: stream %q: %w", id, ErrNotFound)
}

func errNoChannel(streamID, channelID string) error {
	return fmt.Errorf("catalog: stream %q channel %q: %w", streamID, channelID, ErrChannelNotFound)
}

func (c *Catalog) startAll() error {
	for _, id := range sortedKeys(c.cfg.Streams) {
		st := c.cfg.Streams[id]
		for _, channelID := range sortedKeys(st.Channels) {
			if err := c.start(id, channelID, st.Channels[channelID]); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Catalog) start(streamID, channelID string, ch config.Channel) error {
	ctx, cancel := context.WithCancel(c.root)
	hub := relay.NewHub(ctx, hubOptions(c.dial))
	if err := hub.Add(RelayName(streamID, channelID), relayConfig(ch)); err != nil {
		cancel()
		hub.Wait()
		return err
	}
	if c.hubs[streamID] == nil {
		c.hubs[streamID] = map[string]*running{}
	}
	c.hubs[streamID][channelID] = &running{cancel: cancel, hub: hub}
	return nil
}

func (c *Catalog) restart(streamID, channelID string, ch config.Channel) error {
	c.stop(streamID, channelID)
	return c.start(streamID, channelID, ch)
}

func (c *Catalog) stop(streamID, channelID string) {
	streams := c.hubs[streamID]
	r := streams[channelID]
	if r == nil {
		return
	}
	r.stop()
	delete(streams, channelID)
	if len(streams) == 0 {
		delete(c.hubs, streamID)
	}
}

func (c *Catalog) stopStream(id string) {
	streams := c.hubs[id]
	all := make([]*running, 0, len(streams))
	for _, r := range streams {
		r.cancel()
		all = append(all, r)
	}
	for _, r := range all {
		r.hub.Wait()
	}
	delete(c.hubs, id)
}

func (c *Catalog) stopAll() {
	var all []*running
	for _, streams := range c.hubs {
		for _, r := range streams {
			r.cancel()
			all = append(all, r)
		}
	}
	for _, r := range all {
		r.hub.Wait()
	}
	c.hubs = map[string]map[string]*running{}
}

func (r *running) stop() {
	r.cancel()
	r.hub.Wait()
}

func hubOptions(dial relay.Dialer) relay.Options {
	return relay.Options{
		Dial:          dial,
		RetryDelay:    retryDelay,
		IdleTimeout:   idleTimeout,
		PacketTimeout: silenceTimeout,
		CodecTimeout:  codecTimeout,
	}
}

// relayConfig maps a resolved channel onto a relay source.
// audio false is DisableAudio. status is not a relay setting.
func relayConfig(ch config.Channel) relay.Config {
	return relay.Config{
		URL:          ch.URL,
		OnDemand:     ch.OnDemand,
		DisableAudio: !ch.Audio,
		Debug:        ch.Debug,
		UDP:          ch.UDP,
		InsecureTLS:  ch.InsecureSkipVerify,
	}
}
