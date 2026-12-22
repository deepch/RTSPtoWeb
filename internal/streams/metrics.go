package streams

import (
	"time"

	"github.com/deepch/vdk/av"
)

// Metrics describes source activity without opening another viewer.
type Metrics struct {
	DialMS     int64   `json:"dial_ms"`
	FPS        float64 `json:"fps"`
	Bits       int64   `json:"bps"`
	Errors     int64   `json:"errors"`
	Reconnects int64   `json:"reconnects"`
	Uptime     int64   `json:"uptime_s"`
	Age        *int64  `json:"packet_age_ms,omitempty"`
}

type meter struct {
	Metrics
	since, start, last time.Time
	frames, bytes      int64
}

func (c *Channel) Metrics() Metrics {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.meter.Metrics
	if !c.meter.since.IsZero() {
		m.Uptime = int64(time.Since(c.meter.since).Seconds())
		if !c.meter.last.IsZero() {
			age := time.Since(c.meter.last).Milliseconds()
			m.Age = &age
			if age > 2000 {
				m.FPS = 0
				m.Bits = 0
			}
		}
	}
	return m
}

func (c *Channel) observe(p *av.Packet) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := &c.meter
	m.last = time.Now()
	m.bytes += int64(len(p.Data))
	if i := int(p.Idx); i >= 0 && i < len(c.codecs) && c.codecs[i] != nil && c.codecs[i].Type().IsVideo() {
		m.frames++
	}
	if dt := m.last.Sub(m.start).Seconds(); dt >= 1 {
		m.FPS = float64(m.frames) / dt
		m.Bits = int64(float64(m.bytes*8) / dt)
		m.frames, m.bytes, m.start = 0, 0, m.last
	}
}

// Observe the existing source once, regardless of subscriber count.
func (s *trackedSource) Packets() <-chan *av.Packet {
	s.once.Do(func() {
		in := s.Source.Packets()
		s.stopped = make(chan struct{})
		s.out = make(chan *av.Packet)
		go func() {
			defer close(s.stopped)
			defer close(s.out)
			for {
				select {
				case <-s.done:
					return
				case p, ok := <-in:
					if !ok {
						return
					}
					if p != nil {
						s.ch.observe(p)
					}
					select {
					case s.out <- p:
					case <-s.done:
						return
					}
				}
			}
		}()
	})
	return s.out
}
