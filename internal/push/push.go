// Package push publishes a channel to RTMP servers (YouTube, Twitch, any
// rtmp:// or rtmps:// ingest) and keeps it published: it reconnects after
// errors and camera outages, adds a silent audio track when the service
// needs one, and reports the state of every target.
//
// push.go is taken from RTSPtoRTMP internal/push/push.go
// (github.com/deepch/RTSPtoRTMP d279b12), the publishing itself follows vdk
// example/rtsp-to-rtmp (format/rtmp DialTimeout and WriteHeader, client
// only). The adaptation to the model "stream -> channels": a Pusher reads a
// channel of internal/streams (Source) instead of a relay.Stream, its viewer
// also ends on the channel's Done, and manager.go runs the push targets of
// every channel from config.json.
package push

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	neturl "net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec/aacparser"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/deepch/vdk/format/rtmp"
)

// Audio modes, as in the config.
const (
	AudioAuto   = "auto"
	AudioCamera = "camera"
	AudioSilent = "silent"
	AudioNone   = "none"
)

// States of a target.
const (
	StateConnecting = "connecting"
	StateLive       = "live"
	StateError      = "error"
)

// Errors of a session.
var (
	ErrNoVideo       = errors.New("the camera sends no H.264 or H.265 video")
	ErrNoPackets     = errors.New("no packets from the camera")
	ErrCodecsChanged = errors.New("the camera changed its video parameters")
	ErrStopped       = errors.New("channel stopped")
)

// Source is the channel a Pusher publishes: a *streams.Channel. The viewer
// of Subscribe is read until Done is closed, as the players do.
type Source interface {
	Codecs(ctx context.Context) ([]av.CodecData, error)
	Subscribe() (*relay.Viewer, error)
	Done() <-chan struct{}
}

// Publisher is an RTMP connection that publishes.
type Publisher interface {
	WriteHeader([]av.CodecData) error
	WritePacket(av.Packet) error
	Close() error
	TxBytes() uint64
}

// Options tune a Pusher. Zero values take the defaults.
type Options struct {
	// Audio is AudioAuto (default), AudioCamera, AudioSilent or AudioNone.
	Audio string
	// Dial opens a publishing connection. Default DialRTMP.
	Dial func(ctx context.Context, url string) (Publisher, error)
	// RetryMin and RetryMax bound the pause before reconnecting; it
	// doubles after every failure. Default 2 s and 30 s.
	RetryMin, RetryMax time.Duration
	// NoPacketTimeout ends a session whose camera sent nothing for this
	// long. Default 20 s.
	NoPacketTimeout time.Duration
	// Logf receives events. Default: none.
	Logf func(format string, args ...any)
}

func (o *Options) defaults() {
	if o.Audio == "" {
		o.Audio = AudioAuto
	}
	if o.Dial == nil {
		o.Dial = DialRTMP
	}
	if o.RetryMin <= 0 {
		o.RetryMin = 2 * time.Second
	}
	if o.RetryMax <= 0 {
		o.RetryMax = 30 * time.Second
	}
	if o.NoPacketTimeout <= 0 {
		o.NoPacketTimeout = 20 * time.Second
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
}

// Status is a snapshot of a target.
type Status struct {
	State string `json:"state"`
	// Error is the last error; it stays while reconnecting.
	Error string `json:"error,omitempty"`
	// Since is when the state last changed.
	Since time.Time `json:"since"`
	// Video and Audio describe what is sent, e.g. "H.264 1920×1080" and
	// "AAC 48 kHz" or "silent AAC".
	Video string `json:"video,omitempty"`
	Audio string `json:"audio,omitempty"`
	// Bytes sent in this session and the bitrate over the last seconds.
	Bytes   uint64 `json:"bytes"`
	Bitrate int64  `json:"bitrate"` // bit/s
	// Sessions counts the connections made.
	Sessions int `json:"sessions"`
}

// Pusher publishes one stream to one URL. Create it with New, start it
// with Run.
type Pusher struct {
	name   string
	url    string
	stream Source
	opts   Options

	mu       sync.Mutex
	status   Status
	rate     []sample
	sessions int
}

type sample struct {
	at    time.Time
	bytes uint64
}

// New returns a Pusher for stream to url.
func New(name string, stream Source, url string, opts Options) *Pusher {
	opts.defaults()
	p := &Pusher{name: name, url: url, stream: stream, opts: opts}
	p.status = Status{State: StateConnecting, Since: time.Now()}
	return p
}

// Status returns the current state.
func (p *Pusher) Status() Status {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.status
	st.Sessions = p.sessions
	if n := len(p.rate); n >= 2 {
		a, b := p.rate[0], p.rate[n-1]
		if d := b.at.Sub(a.at).Seconds(); d > 0 && b.bytes >= a.bytes {
			st.Bitrate = int64(float64(b.bytes-a.bytes) * 8 / d)
		}
	}
	return st
}

func (p *Pusher) setState(state string, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.status.State != state {
		p.status.Since = time.Now()
	}
	p.status.State = state
	if err != nil {
		p.status.Error = err.Error()
	} else if state == StateLive {
		p.status.Error = ""
	}
	if state != StateLive {
		p.rate = nil
	}
}

// Run publishes until ctx ends, reconnecting after errors.
func (p *Pusher) Run(ctx context.Context) {
	delay := p.opts.RetryMin
	for ctx.Err() == nil {
		start := time.Now()
		err := scrub(p.session(ctx), p.url)
		if ctx.Err() != nil {
			return
		}
		p.opts.Logf("push %q: %v", p.name, err)
		p.setState(StateError, err)
		if errors.Is(err, ErrCodecsChanged) {
			continue // publish again right away with the new parameters
		}
		if time.Since(start) > p.opts.RetryMax {
			delay = p.opts.RetryMin // it ran for a while: not a crash loop
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return
		}
		delay = min(delay*2, p.opts.RetryMax)
	}
}

// session publishes once: wait for the camera, connect, send packets.
func (p *Pusher) session(ctx context.Context) error {
	p.setState(StateConnecting, nil)
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	codecs, err := p.stream.Codecs(cctx)
	cancel()
	if err != nil {
		return err
	}
	plan, err := makePlan(codecs, p.opts.Audio)
	if err != nil {
		return err
	}
	v, err := p.stream.Subscribe()
	if err != nil {
		return err
	}
	defer v.Close()
	_, gen := v.Codecs()

	conn, err := p.opts.Dial(ctx, p.url)
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.sessions++
	p.status.Video, p.status.Audio, p.status.Bytes = plan.video, plan.audio, 0
	p.mu.Unlock()
	defer conn.Close()
	// Closing the connection unblocks a write stuck on a dead network.
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if err := conn.WriteHeader(plan.out); err != nil {
		return err
	}
	p.opts.Logf("push %q: publishing %s%s", p.name, plan.video, map[bool]string{true: " + " + plan.audio, false: ""}[plan.audio != ""])

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	silence := time.NewTimer(p.opts.NoPacketTimeout)
	defer silence.Stop()
	var (
		started bool
		base    time.Duration
		nextAAC time.Duration // time of the next silent frame
	)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.stream.Done():
			return ErrStopped
		case <-tick.C:
			p.sample(conn)
		case <-silence.C:
			return ErrNoPackets
		case pkt := <-v.Packets():
			silence.Reset(p.opts.NoPacketTimeout)
			if now, g := v.Codecs(); g != gen && now != nil {
				gen = g
				if !sameCodecs(codecs, now) {
					return ErrCodecsChanged
				}
			}
			out, ok := plan.route(pkt)
			if !ok {
				continue
			}
			// Start at a key frame, with time 0.
			if !started {
				if out.Idx != 0 || !out.IsKeyFrame {
					continue
				}
				started, base = true, out.Time
				p.setState(StateLive, nil)
			}
			if out.Time -= base; out.Time < 0 {
				continue
			}
			if plan.silent && out.Idx == 0 {
				for nextAAC <= out.Time {
					if err := conn.WritePacket(av.Packet{Idx: 1, Data: silentFrame, Time: nextAAC, Duration: silentDuration}); err != nil {
						return err
					}
					nextAAC += silentDuration
				}
			}
			if err := conn.WritePacket(out); err != nil {
				return err
			}
		}
	}
}

// sample records the bytes sent. It runs on the session goroutine, which
// also writes, so TxBytes needs no lock.
func (p *Pusher) sample(conn Publisher) {
	n := conn.TxBytes()
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status.Bytes = n
	p.rate = append(p.rate, sample{time.Now(), n})
	if len(p.rate) > 6 {
		p.rate = p.rate[1:]
	}
}

// plan maps camera tracks to the published ones: video is track 0, audio
// (camera or silent) track 1.
type plan struct {
	out          []av.CodecData
	videoIdx     int8
	audioIdx     int8 // camera track, -1 for none
	silent       bool
	video, audio string
}

func makePlan(codecs []av.CodecData, mode string) (*plan, error) {
	pl := &plan{videoIdx: -1, audioIdx: -1}
	var aac av.CodecData
	for i, c := range codecs {
		switch c.Type() {
		case av.H264, av.H265:
			if pl.videoIdx < 0 {
				pl.videoIdx = int8(i)
				pl.out = append(pl.out, c)
				pl.video = describeVideo(c)
			}
		case av.AAC:
			if aac == nil {
				aac, pl.audioIdx = c, int8(i)
			}
		}
	}
	if pl.videoIdx < 0 {
		return nil, ErrNoVideo
	}
	switch {
	case mode == AudioNone, mode == AudioCamera && aac == nil:
		pl.audioIdx = -1
	case mode == AudioSilent, mode == AudioAuto && aac == nil:
		pl.audioIdx = -1
		pl.silent = true
		pl.out = append(pl.out, silentCodec)
		pl.audio = "silent AAC"
	default:
		pl.out = append(pl.out, aac)
		pl.audio = fmt.Sprintf("AAC %g kHz", float64(aac.(av.AudioCodecData).SampleRate())/1000)
	}
	return pl, nil
}

// route returns the packet as published, or false to drop it.
func (pl *plan) route(pkt av.Packet) (av.Packet, bool) {
	switch pkt.Idx {
	case pl.videoIdx:
		pkt.Idx = 0
		return pkt, true
	case pl.audioIdx:
		pkt.Idx = 1
		return pkt, true
	}
	return pkt, false
}

func describeVideo(c av.CodecData) string {
	name := "H.264"
	if c.Type() == av.H265 {
		name = "H.265"
	}
	if v, ok := c.(av.VideoCodecData); ok && v.Width() > 0 {
		return fmt.Sprintf("%s %d×%d", name, v.Width(), v.Height())
	}
	return name
}

// Silence: one AAC-LC frame, mono, 44.1 kHz, 1024 samples.
var (
	silentFrame    = []byte{0x21, 0x10, 0x04, 0x60, 0x8c, 0x1c}
	silentDuration = time.Duration(1024) * time.Second / 44100
	silentCodec    = func() av.CodecData {
		c, err := aacparser.NewCodecDataFromMPEG4AudioConfig(aacparser.MPEG4AudioConfig{
			ObjectType: aacparser.AOT_AAC_LC, SampleRate: 44100, SampleRateIndex: 4,
			ChannelConfig: 1, ChannelLayout: av.CH_MONO,
		})
		if err != nil {
			panic(err)
		}
		return c
	}()
)

// sameCodecs reports whether a reconnected camera sends the same tracks
// with the same parameters.
func sameCodecs(a, b []av.CodecData) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == nil || b[i] == nil || a[i].Type() != b[i].Type() {
			return false
		}
		switch x := a[i].(type) {
		case h264parser.CodecData:
			if !bytes.Equal(x.AVCDecoderConfRecordBytes(), b[i].(h264parser.CodecData).AVCDecoderConfRecordBytes()) {
				return false
			}
		case h265parser.CodecData:
			if !bytes.Equal(x.AVCDecoderConfRecordBytes(), b[i].(h265parser.CodecData).AVCDecoderConfRecordBytes()) {
				return false
			}
		case aacparser.CodecData:
			if !bytes.Equal(x.MPEG4AudioConfigBytes(), b[i].(aacparser.CodecData).MPEG4AudioConfigBytes()) {
				return false
			}
		}
	}
	return true
}

// writeTimeout bounds every write to the RTMP server.
const writeTimeout = 15 * time.Second

// DialRTMP connects to an rtmp:// or rtmps:// URL and starts publishing.
func DialRTMP(ctx context.Context, url string) (Publisher, error) {
	type result struct {
		c   *rtmp.Conn
		err error
	}
	ch := make(chan result, 1)
	go func() {
		c, err := rtmp.DialTimeout(url, 10*time.Second)
		ch <- result{c, err}
	}()
	select {
	case r := <-ch:
		if r.err != nil {
			return nil, r.err
		}
		return &rtmpPublisher{c: r.c}, nil
	case <-ctx.Done():
		go func() {
			if r := <-ch; r.c != nil {
				r.c.Close()
			}
		}()
		return nil, ctx.Err()
	}
}

type rtmpPublisher struct {
	c    *rtmp.Conn
	once sync.Once
	err  error
}

// WriteHeader runs the handshake, connect and publish, then sends the
// codec headers.
func (p *rtmpPublisher) WriteHeader(codecs []av.CodecData) error {
	p.c.NetConn().SetDeadline(time.Now().Add(writeTimeout))
	if err := p.c.WriteHeader(codecs); err != nil {
		return err
	}
	// The server may stay silent while we publish; only writes are timed.
	p.c.NetConn().SetReadDeadline(time.Time{})
	return nil
}

func (p *rtmpPublisher) WritePacket(pkt av.Packet) error {
	p.c.NetConn().SetWriteDeadline(time.Now().Add(writeTimeout))
	return p.c.WritePacket(pkt)
}

// Close ends the connection gracefully: a stuck write is cut short, the
// server gets a FIN after the last packet and what it sent us is read.
// Closing with unread data would send a reset instead, which makes the
// server drop the tail of the stream, and some servers miss it entirely.
func (p *rtmpPublisher) Close() error {
	p.once.Do(func() {
		nc := p.c.NetConn()
		nc.SetWriteDeadline(time.Now())
		if cw, ok := nc.(interface{ CloseWrite() error }); ok && cw.CloseWrite() == nil {
			nc.SetReadDeadline(time.Now().Add(time.Second))
			io.Copy(io.Discard, nc)
		}
		p.err = nc.Close()
	})
	return p.err
}
func (p *rtmpPublisher) TxBytes() uint64 { return p.c.TxBytes() }

// scrub hides the stream key and the password of url in err, should a
// library or the server echo them back: errors are logged and shown.
func scrub(err error, url string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if u, perr := neturl.Parse(url); perr == nil {
		if key := path.Base(u.Path); len(key) >= 4 && key != "/" {
			msg = strings.ReplaceAll(msg, key, "••••")
		}
		if pw, ok := u.User.Password(); ok && pw != "" {
			msg = strings.ReplaceAll(msg, pw, "xxxxx")
		}
	}
	if msg == err.Error() {
		return err
	}
	return scrubbed{msg, err}
}

type scrubbed struct {
	msg string
	err error
}

func (e scrubbed) Error() string { return e.msg }
func (e scrubbed) Unwrap() error { return e.err }
