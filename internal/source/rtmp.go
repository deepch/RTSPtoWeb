// Package source opens a channel URL for a relay hub.
//
// rtmp:// is read with format/rtmp.DialTimeout. rtsp:// and rtsps:// use
// relay.DialRTSP. Any other scheme is an error. format/rtspv2 is not used.
package source

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/format/rtmp"
)

const (
	// dialTimeout is the TCP dial limit for rtmp://.
	// relay.DialRTSP uses the same 3s limit for rtsp:// and rtsps://.
	dialTimeout = 3 * time.Second
	// setupTimeout bounds Streams. A silent server must not hold Hub.Wait
	// longer than the relay codec wait.
	setupTimeout = 10 * time.Second
)

// Dial opens cfg.URL. It is a relay.Dialer.
// Errors name the scheme and host, never the raw URL: a password may sit in
// the userinfo, and url.Error quotes the original string.
func Dial(cfg relay.Config) (relay.Source, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, parseErr(err)
	}
	switch strings.ToLower(u.Scheme) {
	case "rtmp":
		return dialRTMP(cfg)
	case "rtsp", "rtsps":
		return dialRTSP(cfg)
	default:
		if u.Scheme == "" {
			return nil, errors.New("source: url has no scheme")
		}
		return nil, fmt.Errorf("source: unsupported scheme %q", u.Scheme)
	}
}

// parseErr reports a parse failure without the raw URL.
// url.Error.Error includes that string, so it is not wrapped.
func parseErr(err error) error {
	reason := "invalid url"
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		reason = ue.Err.Error()
		if ue.URL != "" && strings.Contains(reason, ue.URL) {
			reason = "invalid url"
		}
	}
	return fmt.Errorf("source: parse url: %s", reason)
}

func dialRTSP(cfg relay.Config) (relay.Source, error) {
	src, err := relay.DialRTSP(cfg)
	if err != nil {
		// DialRTSP formats the URL with url.Redacted, which keeps the query.
		return nil, dialErr("rtsp", cfg.URL, err)
	}
	return src, nil
}

func dialRTMP(cfg relay.Config) (relay.Source, error) {
	conn, err := rtmp.DialTimeout(cfg.URL, dialTimeout)
	if err != nil {
		return nil, dialErr("rtmp", cfg.URL, err)
	}

	type result struct {
		codecs []av.CodecData
		err    error
	}
	done := make(chan result, 1)
	go func() {
		codecs, err := conn.Streams()
		done <- result{codecs, err}
	}()

	var r result
	select {
	case r = <-done:
	case <-time.After(setupTimeout):
		conn.Close()
		<-done
		r.err = errors.New("rtmp: setup timed out")
	}
	if r.err != nil {
		conn.Close()
		return nil, dialErr("rtmp", cfg.URL, r.err)
	}

	codecs, remap := filterAudio(r.codecs, cfg.DisableAudio)
	s := &rtmpSource{
		conn:    conn,
		codecs:  codecs,
		remap:   remap,
		packets: make(chan *av.Packet, 64),
		signals: make(chan int, 4),
		done:    make(chan struct{}),
	}
	go s.read()
	return s, nil
}

// filterAudio drops audio codecs when the channel set audio to false.
// Packet.Idx has to keep indexing the slice Codecs returns.
func filterAudio(codecs []av.CodecData, drop bool) ([]av.CodecData, []int8) {
	remap := make([]int8, len(codecs))
	if !drop {
		for i := range remap {
			remap[i] = int8(i)
		}
		return slices.Clone(codecs), remap
	}
	out := make([]av.CodecData, 0, len(codecs))
	for i, c := range codecs {
		if c != nil && c.Type().IsAudio() {
			remap[i] = -1
			continue
		}
		remap[i] = int8(len(out))
		out = append(out, c)
	}
	return out, remap
}

// rtmpSource is a playing RTMP connection.
type rtmpSource struct {
	mu      sync.Mutex
	conn    *rtmp.Conn
	codecs  []av.CodecData
	remap   []int8
	packets chan *av.Packet
	signals chan int
	done    chan struct{}
	once    sync.Once
}

func (s *rtmpSource) read() {
	for {
		pkt, err := s.conn.ReadPacket()
		if err != nil {
			s.signal(relay.SignalStop)
			return
		}
		idx := int(pkt.Idx)
		if idx < 0 || idx >= len(s.remap) || s.remap[idx] < 0 {
			continue
		}
		pkt.Idx = s.remap[idx]
		p := pkt
		select {
		case s.packets <- &p:
		case <-s.done:
			return
		}
	}
}

func (s *rtmpSource) signal(sig int) {
	select {
	case s.signals <- sig:
	case <-s.done:
	}
}

func (s *rtmpSource) Codecs() []av.CodecData {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.codecs)
}

func (s *rtmpSource) Packets() <-chan *av.Packet { return s.packets }
func (s *rtmpSource) Signals() <-chan int        { return s.signals }

// Close ends the session. The reader exits on the closed connection.
func (s *rtmpSource) Close() {
	s.once.Do(func() {
		close(s.done)
		s.conn.Close()
	})
}

// dialErr attaches a location with no userinfo and no query.
// An error whose text still contains either is not wrapped: Error would
// keep that text, and the hub logs it with %v.
func dialErr(kind, raw string, err error) error {
	loc := redact(raw)
	if cause, ok := cleanCause(err, raw); ok {
		return fmt.Errorf("source: %s %s: %w", kind, loc, cause)
	}
	msg := scrub(err.Error(), raw)
	if msg == "" || leaks(msg, raw) {
		msg = "dial failed"
	}
	return fmt.Errorf("source: %s %s: %s", kind, loc, msg)
}

// cleanCause returns the first error in the chain whose text has no
// userinfo and no query. The caller may wrap that error.
func cleanCause(err error, raw string) (error, bool) {
	for err != nil {
		if !leaks(err.Error(), raw) {
			return err, true
		}
		err = errors.Unwrap(err)
	}
	return nil, false
}

func leaks(msg, raw string) bool {
	if raw != "" && strings.Contains(msg, raw) {
		return true
	}
	for _, part := range secretParts(raw) {
		if part != "" && strings.Contains(msg, part) {
			return true
		}
	}
	return false
}

func scrub(msg, raw string) string {
	parts := secretParts(raw)
	if raw != "" {
		parts = append(parts, raw)
	}
	if u, err := url.Parse(raw); err == nil && u.RawQuery != "" {
		parts = append(parts, "?"+u.RawQuery)
	}
	slices.SortFunc(parts, func(a, b string) int { return len(b) - len(a) })
	seen := map[string]bool{}
	for _, part := range parts {
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		msg = strings.ReplaceAll(msg, part, "")
	}
	return strings.TrimSpace(msg)
}

// secretParts lists strings an error must not keep: userinfo, the password,
// the query, and url.Redacted (username and query included).
func secretParts(raw string) []string {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	var out []string
	if u.User != nil {
		if s := u.User.String(); s != "" {
			out = append(out, s)
		}
		if pass, ok := u.User.Password(); ok && pass != "" {
			out = append(out, pass)
			if name := u.User.Username(); name != "" {
				out = append(out, name+":xxxxx")
			}
		}
	}
	if u.RawQuery != "" {
		out = append(out, u.RawQuery)
		if q, qerr := url.ParseQuery(u.RawQuery); qerr == nil {
			for _, vals := range q {
				for _, v := range vals {
					if v != "" {
						out = append(out, v)
					}
				}
			}
		}
	}
	if u.Fragment != "" {
		out = append(out, u.Fragment)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		if redacted := u.Redacted(); redacted != "" {
			out = append(out, redacted)
		}
	}
	return out
}

// redact is a URL safe to put in an error or a log line.
func redact(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "url"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	u.ForceQuery = false
	s := u.String()
	if s == "" {
		return "url"
	}
	return s
}
