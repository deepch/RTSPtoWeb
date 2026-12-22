package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/pion/webrtc/v4"
)

const trickle = "application/trickle-ice-sdpfrag"

type whepSession struct {
	id, stream, channel string
	owner               [32]byte
	ice                 map[string]string
	peer                Muxer
}

func (s *Server) whepRoutes() {
	const endpoint = "/stream/{uuid}/channel/{channel}/whep"
	for _, pattern := range []string{"HEAD " + endpoint, "POST " + endpoint, "DELETE " + endpoint + "/{session}", "PATCH " + endpoint + "/{session}"} {
		auth := s.tokenAuth(ProtoWebRTC, http.HandlerFunc(s.handleWHEP))
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			if a := r.Header.Get("Authorization"); a != "" && !strings.HasPrefix(a, "Basic ") {
				scheme, token, ok := strings.Cut(a, " ")
				if !ok || !strings.EqualFold(scheme, "Bearer") || token == "" {
					w.WriteHeader(401)
					return
				}
				// Translate on a private copy for the existing video authorization backend.
				r = r.Clone(r.Context())
				q := r.URL.Query()
				q.Set("token", token)
				r.URL.RawQuery = q.Encode()
			}
			auth.ServeHTTP(w, r)
		})
	}
}

func (s *Server) handleWHEP(w http.ResponseWriter, r *http.Request) {
	stream, channel := r.PathValue("uuid"), r.PathValue("channel")
	owner := sha256.Sum256([]byte(r.URL.Query().Get("token")))
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if id := r.PathValue("session"); id != "" {
		v, ok := s.whep.Load(id)
		if !ok {
			w.WriteHeader(404)
			return
		}
		session := v.(*whepSession)
		if session.stream != stream || session.channel != channel || session.owner != owner {
			w.WriteHeader(404)
			return
		}
		if r.Method == "DELETE" {
			s.whep.Delete(id)
			session.peer.Close()
			w.WriteHeader(200)
			return
		}
		if mt == "application/sdp" {
			w.WriteHeader(422)
			return
		}
		if mt != trickle {
			w.WriteHeader(415)
			return
		}
		patchICE(w, r, session)
		return
	}
	ch, err := s.reg.Channel(stream, channel)
	if err != nil {
		w.WriteHeader(404)
		return
	}
	w.Header().Set("Link", `<urn:ietf:params:whep>; rel="profile"`)
	if r.Method == "HEAD" {
		w.Header().Set("Content-Type", "application/sdp")
		w.WriteHeader(200)
		return
	}
	if mt != "application/sdp" {
		w.WriteHeader(415)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOfferBody))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	offer := string(body)
	if !strings.HasPrefix(offer, "v=0") || strings.Contains(offer, "\na=sendonly") || strings.Contains(offer, "\na=inactive") {
		w.WriteHeader(400)
		return
	}
	session := &whepSession{id: rand.Text(), stream: stream, channel: channel, owner: owner}
	session.ice = make(map[string]string)
	for line := range strings.SplitSeq(offer, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && (key == "a=ice-ufrag" || key == "a=ice-pwd") {
			if _, exists := session.ice[key]; !exists {
				session.ice[key] = value
			}
		}
	}
	answer, err := s.negotiate(r.Context(), ch, base64.StdEncoding.EncodeToString(body), session)
	if err != nil {
		webrtcFail(w, r, err)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(answer)
	if err != nil || r.Context().Err() != nil {
		session.peer.Close()
		w.WriteHeader(500)
		return
	}
	w.Header().Set("Content-Type", "application/sdp")
	w.Header().Set("Location", r.URL.EscapedPath()+"/"+session.id)
	// WHEP always multiplexes RTP and RTCP on the same transport.
	if !strings.Contains(string(raw), "a=rtcp-mux-only") {
		raw = []byte(strings.ReplaceAll(string(raw), "a=rtcp-mux\r\n", "a=rtcp-mux\r\na=rtcp-mux-only\r\n"))
	}
	w.WriteHeader(201)
	if _, err = w.Write(raw); err != nil {
		session.peer.Close()
	}
}

func patchICE(w http.ResponseWriter, r *http.Request, session *whepSession) {
	peer, ok := session.peer.(interface {
		AddICECandidate(webrtc.ICECandidateInit) error
	})
	if !ok || r.Header.Get("If-Match") == "*" {
		w.WriteHeader(422)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxOfferBody))
	if err != nil {
		w.WriteHeader(413)
		return
	}
	var candidates []webrtc.ICECandidateInit
	for line := range strings.SplitSeq(string(body), "\n") {
		line = strings.TrimSpace(line)
		if key, value, ok := strings.Cut(line, ":"); ok && (key == "a=ice-ufrag" || key == "a=ice-pwd") && session.ice[key] != value {
			w.WriteHeader(422)
			return
		}
		if strings.HasPrefix(line, "a=candidate:") || line == "a=end-of-candidates" {
			candidate := strings.TrimPrefix(line, "a=")
			if candidate == "end-of-candidates" {
				candidate = ""
			}
			candidates = append(candidates, webrtc.ICECandidateInit{Candidate: candidate})
		}
	}
	if len(candidates) == 0 || len(candidates) > 128 {
		w.WriteHeader(400)
		return
	}
	for _, candidate := range candidates {
		if err := peer.AddICECandidate(candidate); err != nil {
			w.WriteHeader(400)
			return
		}
	}
	w.WriteHeader(204)
}
