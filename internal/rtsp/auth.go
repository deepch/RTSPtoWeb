package rtsp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/deepch/vdk/av"
)

// ErrNotFound is returned by Source when the stream channel does not exist.
// The server answers that with RTSP 404.
var ErrNotFound = errors.New("rtsp: stream not found")

// Source supplies codec data and media packets for one stream channel.
// streamID is the {uuid} path segment and channelID is the {channel} segment.
// Packet.Idx indexes the slice returned by Codecs.
//
// Packets must close its channel when ctx is canceled.
// Send on that channel must also select on ctx so a slow client cannot
// block the source after the session ends.
// This package does not import a catalog. The caller adapts its own storage.
type Source interface {
	Codecs(ctx context.Context, streamID, channelID string) ([]av.CodecData, error)
	Packets(ctx context.Context, streamID, channelID string) (<-chan av.Packet, error)
}

// Authorizer decides whether a token may open a stream channel.
// ok false is RTSP 401. A nil Authorizer allows every request.
type Authorizer interface {
	Authorize(streamID, channelID, token, remote string) (ok bool, err error)
}

// AuthorizerFunc is a function Authorizer.
type AuthorizerFunc func(streamID, channelID, token, remote string) (bool, error)

// Authorize calls the function.
func (f AuthorizerFunc) Authorize(streamID, channelID, token, remote string) (bool, error) {
	return f(streamID, channelID, token, remote)
}

// TokenBackend is the remote token check used by the existing server.
// It POSTs JSON and allows the session only when the backend answers
// HTTP 200 with {"status":"1"}. Any other result, including HTTP 401
// and a redirect, is RTSP 401. The client that sends the request does
// not follow redirects, so a 307 cannot carry the token JSON to another
// host. A caller-supplied client is copied; its CheckRedirect is unchanged.
type TokenBackend struct {
	URL string
	// HTTP is optional. The default client times out after one second.
	// A non-nil client is copied. CheckRedirect on the copy returns
	// ErrUseLastResponse.
	HTTP *http.Client
}

type tokenRequest struct {
	Proto   string `json:"proto,omitempty"`
	Stream  string `json:"stream,omitempty"`
	Channel string `json:"channel,omitempty"`
	Token   string `json:"token,omitempty"`
	IP      string `json:"ip,omitempty"`
}

type tokenResponse struct {
	Status string `json:"status,omitempty"`
}

// Authorize calls the token backend. A refused or unreachable backend
// returns ok false and a nil error, which the server sends as 401.
func (b TokenBackend) Authorize(streamID, channelID, token, remote string) (bool, error) {
	if b.URL == "" {
		return false, nil
	}
	payload, err := json.Marshal(tokenRequest{
		Proto:   "RTSP",
		Stream:  streamID,
		Channel: channelID,
		Token:   token,
		IP:      remote,
	})
	if err != nil {
		return false, nil
	}
	req, err := http.NewRequest(http.MethodPost, b.URL, bytes.NewReader(payload))
	if err != nil {
		return false, nil
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	base := b.HTTP
	if base == nil {
		base = &http.Client{Timeout: time.Second}
	}
	// Copy so the caller's CheckRedirect stays as they set it.
	// The request client never follows a redirect.
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return false, nil
	}
	var res tokenResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&res); err != nil {
		return false, nil
	}
	return res.Status == "1", nil
}
