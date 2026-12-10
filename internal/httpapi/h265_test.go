package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/server"
	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h265parser"
	"github.com/gobwas/ws"
	"github.com/gobwas/ws/wsutil"
)

// Offers produced by pion outside this module. The with-H265 offer is a
// recvonly video m-line that lists H265. The other offer lists H264 only.
const offerWithH265 = `
v=0
o=- 8395519092269814781 1796853351 IN IP4 0.0.0.0
s=-
t=0 0
a=msid-semantic:WMS *
a=fingerprint:sha-256 1E:00:47:37:B6:72:91:33:F2:12:DD:7B:C9:F2:CC:10:18:DE:20:EA:B3:98:D6:61:80:B1:47:C9:C8:31:2E:A5
a=extmap-allow-mixed
a=cryptex
a=group:BUNDLE 0 1
m=video 9 UDP/TLS/RTP/SAVPF 116 102
c=IN IP4 0.0.0.0
a=setup:actpass
a=mid:0
a=ice-ufrag:kvpwHqewNqKorTDd
a=ice-pwd:ebWXmcEztjjiCIDaKaVoiFnFiUMAtOyJ
a=rtcp-mux
a=rtcp-rsize
a=rtpmap:116 H265/90000
a=rtcp-fb:116 nack
a=rtcp-fb:116 nack pli
a=rtcp-fb:116 transport-cc
a=rtpmap:102 H264/90000
a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f
a=rtcp-fb:102 nack
a=rtcp-fb:102 nack pli
a=rtcp-fb:102 transport-cc
a=extmap:2 urn:ietf:params:rtp-hdrext:sdes:rtp-stream-id
a=extmap:3 urn:ietf:params:rtp-hdrext:sdes:repaired-rtp-stream-id
a=extmap:4 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01
a=extmap:1 urn:ietf:params:rtp-hdrext:sdes:mid
a=recvonly
a=candidate:2878742611 1 udp 2130706431 127.0.0.1 49280 typ host ufrag kvpwHqewNqKorTDd generation 0
a=candidate:2878742611 2 udp 2130706431 127.0.0.1 49280 typ host ufrag kvpwHqewNqKorTDd generation 0
a=candidate:2721600873 1 udp 2130706431 127.94.0.1 62772 typ host ufrag kvpwHqewNqKorTDd generation 0
a=candidate:2721600873 2 udp 2130706431 127.94.0.1 62772 typ host ufrag kvpwHqewNqKorTDd generation 0
a=end-of-candidates
m=audio 9 UDP/TLS/RTP/SAVPF 8
c=IN IP4 0.0.0.0
a=setup:actpass
a=mid:1
a=ice-ufrag:kvpwHqewNqKorTDd
a=ice-pwd:ebWXmcEztjjiCIDaKaVoiFnFiUMAtOyJ
a=rtcp-mux
a=rtcp-rsize
a=rtpmap:8 PCMA/8000
a=rtcp-fb:8 transport-cc
a=extmap:4 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01
a=recvonly
`

const offerWithoutH265 = `
v=0
o=- 446130002905112925 1796853351 IN IP4 0.0.0.0
s=-
t=0 0
a=msid-semantic:WMS *
a=fingerprint:sha-256 65:03:96:D6:17:9B:3C:40:FB:8F:CC:B3:F0:86:3A:89:A7:00:AD:7B:4B:43:87:83:3A:B0:AE:42:99:E7:40:FC
a=extmap-allow-mixed
a=cryptex
a=group:BUNDLE 0 1
m=video 9 UDP/TLS/RTP/SAVPF 102
c=IN IP4 0.0.0.0
a=setup:actpass
a=mid:0
a=ice-ufrag:gsZlcztVMQrsCQCJ
a=ice-pwd:JiCnYTMRAVMgPUIVVVNDOlnOEjOlzmKY
a=rtcp-mux
a=rtcp-rsize
a=rtpmap:102 H264/90000
a=fmtp:102 level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e01f
a=rtcp-fb:102 nack
a=rtcp-fb:102 nack pli
a=rtcp-fb:102 transport-cc
a=extmap:1 urn:ietf:params:rtp-hdrext:sdes:mid
a=extmap:2 urn:ietf:params:rtp-hdrext:sdes:rtp-stream-id
a=extmap:3 urn:ietf:params:rtp-hdrext:sdes:repaired-rtp-stream-id
a=extmap:4 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01
a=recvonly
a=candidate:2878742611 1 udp 2130706431 127.0.0.1 54738 typ host ufrag gsZlcztVMQrsCQCJ generation 0
a=candidate:2878742611 2 udp 2130706431 127.0.0.1 54738 typ host ufrag gsZlcztVMQrsCQCJ generation 0
a=candidate:2721600873 1 udp 2130706431 127.94.0.1 62631 typ host ufrag gsZlcztVMQrsCQCJ generation 0
a=candidate:2721600873 2 udp 2130706431 127.94.0.1 62631 typ host ufrag gsZlcztVMQrsCQCJ generation 0
a=end-of-candidates
m=audio 9 UDP/TLS/RTP/SAVPF 8
c=IN IP4 0.0.0.0
a=setup:actpass
a=mid:1
a=ice-ufrag:gsZlcztVMQrsCQCJ
a=ice-pwd:JiCnYTMRAVMgPUIVVVNDOlnOEjOlzmKY
a=rtcp-mux
a=rtcp-rsize
a=rtpmap:8 PCMA/8000
a=rtcp-fb:8 transport-cc
a=extmap:4 http://www.ietf.org/id/draft-holmer-rmcat-transport-wide-cc-extensions-01
a=recvonly
`

func TestH265ReachesMuxers(t *testing.T) {
	codec := h265Codec(t)
	if codec.Type() != av.H265 || codec.Type().String() != "H265" {
		t.Fatalf("codec %s", codec.Type())
	}
	nal := []byte{0x26, 0x01, 0xaf, 0x11, 0x22}
	pnal := []byte{0x02, 0x01, 0xd0, 0x44}
	pkts := make([]av.Packet, 8)
	for i := range pkts {
		data := pnal
		if i%4 == 0 {
			data = nal
		}
		pkts[i] = av.Packet{
			IsKeyFrame: i%4 == 0,
			Data:       avcc(data),
			Time:       time.Duration(i) * 40 * time.Millisecond,
			Duration:   40 * time.Millisecond,
		}
	}
	s, hs := newHTTP(t, demoBody("", "", false, true, false, ""))
	s.gather = -1
	var hold atomic.Bool
	s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
		out := make([]av.Packet, len(pkts))
		for i, pkt := range pkts {
			pkt.Data = append([]byte(nil), pkt.Data...)
			out[i] = pkt
		}
		return &packetSource{ctx: ctx, codecs: []av.CodecData{codec}, pkts: out, hold: hold.Load()}, func() {}, nil
	}

	code, msg := call(t, http.MethodGet, hs.URL+"/stream/demo/channel/0/codec", "", "", "")
	if code != http.StatusOK || msg.Status != 1 {
		t.Fatalf("codec %d %s", code, msg.Payload)
	}
	var codecs []codecJSON
	if err := json.Unmarshal(msg.Payload, &codecs); err != nil {
		t.Fatal(err)
	}
	if len(codecs) != 1 || codecs[0].Type != "H265" {
		t.Fatalf("codec json %+v", codecs)
	}

	t.Run("mse", func(t *testing.T) {
		hold.Store(false)
		// Several frames with increasing time still produce a fragment.
		// That case does not prove a lone key frame leaves the init segment.
		want := codec.Tag()
		prev := s.openFn
		s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
			out := make([]av.Packet, 2)
			for i := range out {
				pkt := pkts[i]
				pkt.Data = append([]byte(nil), pkt.Data...)
				out[i] = pkt
			}
			return &packetSource{ctx: ctx, codecs: []av.CodecData{codec}, pkts: out, hold: false}, func() {}, nil
		}
		t.Cleanup(func() { s.openFn = prev })
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, br, _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(hs.URL, "http")+"/stream/demo/channel/0/mse")
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		var rd io.Reader = conn
		if br != nil {
			rd = br
		}
		var sawText, sawInit bool
		for i := 0; i < 4; i++ {
			payload, op, err := wsutil.ReadServerData(wsConn{Reader: rd, Writer: conn})
			if err != nil {
				t.Fatalf("mse read text=%v init=%v: %v", sawText, sawInit, err)
			}
			if i == 0 {
				if op != ws.OpText || string(payload) != want {
					t.Fatalf("mse text %v %q want %q", op, payload, want)
				}
				sawText = true
				continue
			}
			if op != ws.OpBinary {
				t.Fatalf("mse binary %v %q", op, payload)
			}
			if i == 1 {
				if !bytesHas(payload, "ftyp") {
					t.Fatalf("mse init %q", payload)
				}
				sawInit = true
				continue
			}
			if !bytesHas(payload, "moof") {
				t.Fatalf("mse fragment has no moof, len %d", len(payload))
			}
			return
		}
		t.Fatal("mse init without moof")
	})

	t.Run("mse one key", func(t *testing.T) {
		// One key frame, then no further accepted frame. The source stays
		// open, so the fragment cannot be flushed by the stream ending.
		want := codec.Tag()
		prev := s.openFn
		s.openFn = func(ctx context.Context, streamID, channelID string) (server.Source, func(), error) {
			pkt := pkts[0]
			pkt.Data = append([]byte(nil), pkt.Data...)
			return &packetSource{ctx: ctx, codecs: []av.CodecData{codec}, pkts: []av.Packet{pkt}, hold: true}, func() {}, nil
		}
		t.Cleanup(func() { s.openFn = prev })
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		conn, br, _, err := ws.Dial(ctx, "ws"+strings.TrimPrefix(hs.URL, "http")+"/stream/demo/channel/0/mse")
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		var rd io.Reader = conn
		if br != nil {
			rd = br
		}
		for i := 0; i < 3; i++ {
			payload, op, err := wsutil.ReadServerData(wsConn{Reader: rd, Writer: conn})
			if err != nil {
				t.Fatalf("mse one key read %d: %v", i, err)
			}
			switch i {
			case 0:
				if op != ws.OpText || string(payload) != want {
					t.Fatalf("mse text %v %q want %q", op, payload, want)
				}
			case 1:
				if op != ws.OpBinary || !bytesHas(payload, "ftyp") {
					t.Fatalf("mse init %v %q", op, payload)
				}
			default:
				if op != ws.OpBinary || !bytesHas(payload, "moof") || !bytesHas(payload, "mdat") {
					t.Fatalf("mse one key moof %v mdat %v len %d", bytesHas(payload, "moof"), bytesHas(payload, "mdat"), len(payload))
				}
			}
		}
	})

	t.Run("hlsll", func(t *testing.T) {
		hold.Store(true)
		resp, err := http.Get(hs.URL + "/stream/demo/channel/0/hlsll/live/init.mp4")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytesHas(body, "hvc1") {
			t.Fatalf("init %d %q", resp.StatusCode, body)
		}
	})

	t.Run("hls", func(t *testing.T) {
		hold.Store(false)
		resp, err := http.Get(hs.URL + "/stream/demo/channel/0/hls/live/index.m3u8")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytesHas(body, "segment/0/file.m4s") || bytesHas(body, "#EXT-X-PART:") || bytesHas(body, "PRELOAD-HINT") {
			t.Fatalf("playlist %d %s", resp.StatusCode, body)
		}
		resp, err = http.Get(hs.URL + "/stream/demo/channel/0/hls/live/segment/0/file.m4s")
		if err != nil {
			t.Fatal(err)
		}
		body, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytesHas(body, string(nal)) || !bytesHas(body, "moof") {
			t.Fatalf("segment %d has nal %v moof %v len %d", resp.StatusCode, bytesHas(body, string(nal)), bytesHas(body, "moof"), len(body))
		}
		resp, err = http.Get(hs.URL + "/stream/demo/channel/0/hls/live/master.m3u8")
		if err != nil {
			t.Fatal(err)
		}
		body, _ = io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !bytesHas(body, "CODECS") || !bytesHas(body, "hvc1") {
			t.Fatalf("master %d %s", resp.StatusCode, body)
		}
	})

	t.Run("mp4", func(t *testing.T) {
		hold.Store(false)
		resp, err := http.Get(hs.URL + "/stream/demo/channel/0/save/mp4/fragment/1s")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "video/mp4" || !bytesHas(body, "hvc1") {
			t.Fatalf("mp4 %d %s hvc1 %v", resp.StatusCode, resp.Header.Get("Content-Type"), bytesHas(body, "hvc1"))
		}
	})

	t.Run("webrtc", func(t *testing.T) {
		hold.Store(false)
		answer := postOffer(t, hs.URL, offerWithH265)
		if !strings.Contains(answer, "H265") {
			t.Fatalf("answer has no H265\n%s", answer)
		}
		code, raw := postOfferStatus(t, hs.URL, offerWithoutH265)
		if code != http.StatusBadRequest || !bytesHas(raw, "webrtcv4: no codec the peer can play") {
			t.Fatalf("offer without H265: %d %s", code, raw)
		}
	})
}

func postOffer(t *testing.T, base, sdp string) string {
	t.Helper()
	code, body := postOfferStatus(t, base, sdp)
	if code != http.StatusOK {
		t.Fatalf("webrtc %d %s", code, body)
	}
	answer, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(body)))
	if err != nil {
		t.Fatal(err)
	}
	return string(answer)
}

func postOfferStatus(t *testing.T, base, sdp string) (int, []byte) {
	t.Helper()
	form := url.Values{}
	sdp = strings.TrimSpace(sdp) + "\n"
	sdp = strings.ReplaceAll(sdp, "\r\n", "\n")
	sdp = strings.ReplaceAll(sdp, "\n", "\r\n")
	form.Set("data", base64.StdEncoding.EncodeToString([]byte(sdp)))
	resp, err := http.PostForm(base+"/stream/demo/channel/0/webrtc", form)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

func h265Codec(t *testing.T) h265parser.CodecData {
	t.Helper()
	vps, _ := hex.DecodeString("40010c01ffff01600000030090000003000003005dba0240")
	sps, _ := hex.DecodeString("42010101600000030090000003000003005da00280802d165ba924caf0168080000003008000000c84")
	pps, _ := hex.DecodeString("4401c172b44240")
	codec, err := h265parser.NewCodecDataFromVPSAndSPSAndPPS(vps, sps, pps)
	if err != nil {
		t.Fatal(err)
	}
	return codec
}

func avcc(nal []byte) []byte {
	n := len(nal)
	b := []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
	return append(b, nal...)
}

func bytesHas(b []byte, s string) bool {
	return strings.Contains(string(b), s)
}

type packetSource struct {
	ctx    context.Context
	codecs []av.CodecData
	pkts   []av.Packet
	i      int
	hold   bool
}

func (s *packetSource) Codecs() ([]av.CodecData, error) {
	return append([]av.CodecData(nil), s.codecs...), nil
}

func (s *packetSource) Next() (av.Packet, error) {
	if s.i < len(s.pkts) {
		pkt := s.pkts[s.i]
		s.i++
		return pkt, nil
	}
	if s.hold && s.ctx != nil {
		<-s.ctx.Done()
	}
	return av.Packet{}, io.EOF
}

type wsConn struct {
	io.Reader
	io.Writer
}
