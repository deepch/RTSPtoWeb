package source

import (
	"errors"
	"net/url"
	"time"

	"github.com/deepch/vdk/av"
)

// streamsWithin waits for the codecs of a fresh connection, at most
// timeout, and closes it on failure. Streams waits for SPS/PPS, which may
// never come. The pattern is vdk av/relay DialRTSP's setup wait, also used
// by RTMPtoWebRTC internal/server/dial.go.
func streamsWithin(c av.DemuxCloser, timeout time.Duration) ([]av.CodecData, error) {
	type result struct {
		codecs []av.CodecData
		err    error
	}
	done := make(chan result, 1)
	go func() {
		codecs, err := c.Streams()
		done <- result{codecs, err}
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(timeout):
		c.Close()
		<-done
		return nil, errors.New("setup timed out")
	}
	if r.err != nil {
		c.Close()
		return nil, r.err
	}
	return r.codecs, nil
}

// redact hides the password of a source URL for logs and errors; an
// unparsable URL is replaced by what.
func redact(raw, what string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" {
		return what
	}
	return u.Redacted()
}
