package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

// authClient does not follow redirects. A 307 or 308 would resend the
// POST body, including the token, to the next address.
var authClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// RemoteAuthorization asks token.backend before playback.
// token.enable false allows the stream. This is not basic auth.
// The body matches the old process: proto, stream, channel, token, ip.
// Playback is allowed only for HTTP 200 and status "1".
// A redirect, any other status, bad JSON, or a failed request refuses.
// The token, the response body, and the backend error text are not logged.
func (s *Server) authorize(r *http.Request, proto, streamID, channelID string) bool {
	srv := s.cat.Config().Server
	if !srv.Token.Enable {
		return true
	}
	buf, err := json.Marshal(authReq{
		Proto:   proto,
		Stream:  streamID,
		Channel: channelID,
		Token:   r.URL.Query().Get("token"),
		IP:      clientIP(r),
	})
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.Token.Backend, bytes.NewReader(buf))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := authClient.Do(req)
	if err != nil {
		if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return false
	}
	var out authRes
	if err := json.Unmarshal(body, &out); err != nil {
		return false
	}
	return out.Status == "1"
}

func (s *Server) allowStream(w http.ResponseWriter, r *http.Request, proto string) bool {
	streamID := r.PathValue("uuid")
	channelID := r.PathValue("channel")
	if !s.known(streamID, channelID) {
		writeJSON(w, http.StatusInternalServerError, 0, "stream not found")
		return false
	}
	if s.authorize(r, proto, streamID, channelID) {
		return true
	}
	writeJSON(w, http.StatusUnauthorized, 0, "stream request unauthorized")
	return false
}

func (s *Server) known(streamID, channelID string) bool {
	_, ok := s.cat.Config().Streams[streamID].Channels[channelID]
	return ok
}

type authReq struct {
	Proto   string `json:"proto,omitempty"`
	Stream  string `json:"stream,omitempty"`
	Channel string `json:"channel,omitempty"`
	Token   string `json:"token,omitempty"`
	IP      string `json:"ip,omitempty"`
}

type authRes struct {
	Status string `json:"status,omitempty"`
}
