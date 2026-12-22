//go:build parity

package parity

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gobwas/ws"
	"github.com/pion/webrtc/v4"
)

func b64(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

// ---------------------------------------------------------------------------
// MSE over WebSocket (gobwas/ws, frame level so pings are visible)
// ---------------------------------------------------------------------------

type wsEvent struct {
	At      time.Time
	Op      ws.OpCode
	Payload []byte
	Close   int // close code for OpClose; 0 when the TCP connection just ended
	EOF     bool
}

type MSEClient struct {
	conn     net.Conn
	rd       *bufio.Reader
	Events   chan wsEvent
	autoPong bool
	wmu      sync.Mutex
	start    time.Time
}

// dialMSE opens the MSE socket. autoPong answers server pings.
func dialMSE(t testing.TB, base, path string, autoPong bool) (*MSEClient, error) {
	t.Helper()
	u := "ws" + strings.TrimPrefix(base, "http") + path
	d := ws.Dialer{Timeout: 5 * time.Second}
	conn, br, _, err := d.Dial(context.Background(), u)
	if err != nil {
		return nil, err
	}
	c := &MSEClient{conn: conn, Events: make(chan wsEvent, 4096), autoPong: autoPong, start: time.Now()}
	if br != nil {
		c.rd = br
	} else {
		c.rd = bufio.NewReader(conn)
	}
	go c.readLoop()
	t.Cleanup(c.Close)
	return c, nil
}

func (c *MSEClient) readLoop() {
	defer close(c.Events)
	var msg []byte
	var msgOp ws.OpCode
	for {
		h, err := ws.ReadHeader(c.rd)
		if err != nil {
			c.Events <- wsEvent{At: time.Now(), EOF: true}
			return
		}
		p := make([]byte, h.Length)
		if _, err := io.ReadFull(c.rd, p); err != nil {
			c.Events <- wsEvent{At: time.Now(), EOF: true}
			return
		}
		if h.Masked {
			ws.Cipher(p, h.Mask, 0)
		}
		switch {
		case h.OpCode == ws.OpPing:
			c.Events <- wsEvent{At: time.Now(), Op: ws.OpPing}
			if c.autoPong {
				c.write(ws.NewPongFrame(p))
			}
		case h.OpCode == ws.OpPong:
		case h.OpCode == ws.OpClose:
			code := 0
			if len(p) >= 2 {
				code = int(binary.BigEndian.Uint16(p))
			} else {
				code = 1005
			}
			c.Events <- wsEvent{At: time.Now(), Op: ws.OpClose, Close: code}
			return
		case h.OpCode == ws.OpContinuation:
			msg = append(msg, p...)
			if h.Fin {
				c.Events <- wsEvent{At: time.Now(), Op: msgOp, Payload: msg}
				msg = nil
			}
		default:
			if h.Fin {
				c.Events <- wsEvent{At: time.Now(), Op: h.OpCode, Payload: p}
			} else {
				msgOp, msg = h.OpCode, p
			}
		}
	}
}

func (c *MSEClient) write(f ws.Frame) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_ = ws.WriteFrame(c.conn, ws.MaskFrame(f))
}

func (c *MSEClient) Close() { _ = c.conn.Close() }

// NextData returns the next data message (binary/text) within d.
func (c *MSEClient) NextData(d time.Duration) (wsEvent, error) {
	timer := time.NewTimer(d)
	defer timer.Stop()
	for {
		select {
		case e, ok := <-c.Events:
			if !ok || e.EOF {
				return e, io.EOF
			}
			if e.Op == ws.OpClose {
				return e, fmt.Errorf("closed with code %d", e.Close)
			}
			if e.Op == ws.OpBinary || e.Op == ws.OpText {
				return e, nil
			}
		case <-timer.C:
			return wsEvent{}, errors.New("timeout waiting for data")
		}
	}
}

// boxType returns the type of the first ISO BMFF box.
func boxType(b []byte) string {
	if len(b) < 8 {
		return ""
	}
	return string(b[4:8])
}

// hasBox reports whether a top-level box of this type is in b.
func hasBox(b []byte, typ string) bool {
	for len(b) >= 8 {
		size := int(binary.BigEndian.Uint32(b))
		if string(b[4:8]) == typ {
			return true
		}
		if size < 8 || size > len(b) {
			return false
		}
		b = b[size:]
	}
	return false
}

// ---------------------------------------------------------------------------
// WebRTC client (pion)
// ---------------------------------------------------------------------------

type WebRTCResult struct {
	Code        int
	ContentType string
	Body        []byte
	AnswerSDP   string
	PostAt      time.Time
	FirstVideo  time.Time // first video RTP packet
	FirstKey    time.Time // first packet that carries SPS/IDR
	VideoCodec  string
	pc          *webrtc.PeerConnection
	gotVideo    chan struct{}
	gotKey      chan struct{}
	statesMu    sync.Mutex
	ConnectedAt time.Time
}

// startWebRTC posts a recvonly offer as master's UI does: form field data =
// base64(SDP). It returns after the answer is applied.
func startWebRTC(t testing.TB, base, path string, hdr ...string) *WebRTCResult {
	t.Helper()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	r := &WebRTCResult{pc: pc, gotVideo: make(chan struct{}), gotKey: make(chan struct{})}
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeVideo, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	if _, err := pc.AddTransceiverFromKind(webrtc.RTPCodecTypeAudio, webrtc.RTPTransceiverInit{Direction: webrtc.RTPTransceiverDirectionRecvonly}); err != nil {
		t.Fatal(err)
	}
	var once, keyOnce sync.Once
	pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		if s == webrtc.PeerConnectionStateConnected {
			r.statesMu.Lock()
			r.ConnectedAt = time.Now()
			r.statesMu.Unlock()
		}
	})
	pc.OnTrack(func(tr *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		if tr.Kind() != webrtc.RTPCodecTypeVideo {
			go func() {
				for {
					if _, _, err := tr.ReadRTP(); err != nil {
						return
					}
				}
			}()
			return
		}
		r.statesMu.Lock()
		r.VideoCodec = tr.Codec().MimeType
		r.statesMu.Unlock()
		for {
			p, _, err := tr.ReadRTP()
			if err != nil {
				return
			}
			now := time.Now()
			once.Do(func() {
				r.statesMu.Lock()
				r.FirstVideo = now
				r.statesMu.Unlock()
				close(r.gotVideo)
			})
			if h264Key(p.Payload) {
				keyOnce.Do(func() {
					r.statesMu.Lock()
					r.FirstKey = now
					r.statesMu.Unlock()
					close(r.gotKey)
				})
			}
		}
	})
	offer, err := pc.CreateOffer(nil)
	if err != nil {
		t.Fatal(err)
	}
	gather := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		t.Fatal(err)
	}
	<-gather
	form := url.Values{"data": {b64([]byte(pc.LocalDescription().SDP))}}
	req, _ := http.NewRequest("POST", base+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	r.PostAt = time.Now()
	res, err := httpc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r.Body, _ = io.ReadAll(res.Body)
	res.Body.Close()
	r.Code = res.StatusCode
	r.ContentType = res.Header.Get("Content-Type")
	if r.Code != 200 || len(r.Body) == 0 {
		return r
	}
	sdp, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(r.Body)))
	if err != nil {
		t.Fatalf("answer is not base64: %v: %q", err, r.Body)
	}
	r.AnswerSDP = string(sdp)
	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeAnswer, SDP: r.AnswerSDP}); err != nil {
		t.Fatalf("set answer: %v\n%s", err, r.AnswerSDP)
	}
	return r
}

func (r *WebRTCResult) WaitKey(d time.Duration) bool {
	select {
	case <-r.gotKey:
		return true
	case <-time.After(d):
		return false
	}
}

// h264Key: RTP H.264 payload carrying SPS (7) or IDR (5), single NAL,
// STAP-A (24) or FU-A (28) start.
func h264Key(p []byte) bool {
	if len(p) < 2 {
		return false
	}
	switch n := p[0] & 0x1f; n {
	case 5, 7:
		return true
	case 24:
		b := p[1:]
		for len(b) > 2 {
			sz := int(binary.BigEndian.Uint16(b))
			if len(b) < 2+sz || sz == 0 {
				return false
			}
			if t := b[2] & 0x1f; t == 5 || t == 7 {
				return true
			}
			b = b[2+sz:]
		}
	case 28:
		return p[1]&0x80 != 0 && (p[1]&0x1f == 5)
	}
	return false
}

// ---------------------------------------------------------------------------
// ffprobe
// ---------------------------------------------------------------------------

type probeInfo struct {
	Format  string
	Codecs  []string
	Seconds float64
}

func (p probeInfo) hasCodec(c string) bool {
	for _, x := range p.Codecs {
		if x == c {
			return true
		}
	}
	return false
}

func ffprobeFile(t testing.TB, path string) probeInfo {
	t.Helper()
	requireTool(t, "ffprobe")
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name:format=format_name,duration",
		"-of", "json", path).Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("ffprobe %s: %v: %s", path, err, ee.Stderr)
		}
		t.Fatalf("ffprobe %s: %v", path, err)
	}
	var j struct {
		Streams []struct {
			CodecName string `json:"codec_name"`
		} `json:"streams"`
		Format struct {
			FormatName string `json:"format_name"`
			Duration   string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &j); err != nil {
		t.Fatal(err)
	}
	p := probeInfo{Format: j.Format.FormatName}
	fmt.Sscan(j.Format.Duration, &p.Seconds)
	for _, s := range j.Streams {
		p.Codecs = append(p.Codecs, s.CodecName)
	}
	return p
}

func ffprobeBytes(t testing.TB, name string, b []byte) probeInfo {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return ffprobeFile(t, p)
}
