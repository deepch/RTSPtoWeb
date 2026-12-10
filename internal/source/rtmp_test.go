package source

import (
	"bytes"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/av/relay"
	"github.com/deepch/vdk/codec"
	"github.com/deepch/vdk/codec/h264parser"
	"github.com/deepch/vdk/format/rtmp"
)

func TestTimeouts(t *testing.T) {
	if dialTimeout != 3*time.Second || setupTimeout != 10*time.Second {
		t.Fatalf("dial %s setup %s", dialTimeout, setupTimeout)
	}
}

func TestDialScheme(t *testing.T) {
	cases := []struct {
		url     string
		want    string
		refused bool
	}{
		{url: "", want: "no scheme"},
		{url: "127.0.0.1/live", want: "no scheme"},
		{url: "http://127.0.0.1:1/x", want: "unsupported scheme"},
		{url: "rtmps://127.0.0.1:1/live/x", want: "unsupported scheme"},
		{url: "ftp://127.0.0.1:1/x", want: "unsupported scheme"},
		{url: "rtsp://127.0.0.1:1/x", want: "rtsp", refused: true},
		{url: "RTSP://127.0.0.1:1/x", want: "rtsp", refused: true},
		{url: "rtsps://127.0.0.1:1/x", want: "rtsp", refused: true},
		{url: "rtmp://127.0.0.1:1/live/x", want: "rtmp", refused: true},
		{url: "RTMP://user:secret@127.0.0.1:1/live/x", want: "rtmp", refused: true},
	}
	for _, tc := range cases {
		t.Run(tc.url, func(t *testing.T) {
			_, err := Dial(relay.Config{URL: tc.url})
			if err == nil {
				t.Fatal("expected error")
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "secret") {
				t.Fatalf("password leaked: %v", err)
			}
			if tc.refused && !strings.Contains(err.Error(), "connection refused") && !strings.Contains(err.Error(), "connect") {
				t.Fatalf("scheme was not dialed: %v", err)
			}
			if !tc.refused && strings.Contains(err.Error(), "connection refused") {
				t.Fatalf("unsupported scheme was dialed: %v", err)
			}
		})
	}
}

func TestDialOmitsCredentials(t *testing.T) {
	const pass = "пароль"

	t.Run("no scheme", func(t *testing.T) {
		const ascii = "s3cret"
		raw := "//user:" + ascii + "@host/cam"
		_, err := Dial(relay.Config{URL: raw})
		if err == nil {
			t.Fatal("expected error")
		}
		if strings.Contains(err.Error(), ascii) || strings.Contains(err.Error(), raw) {
			t.Fatalf("password leaked: %v", err)
		}
		if !strings.Contains(err.Error(), "no scheme") {
			t.Fatalf("error %v", err)
		}
		// Cyrillic userinfo is rejected by url.Parse, and the raw string
		// used to survive inside the wrapped url.Error.
		raw = "//user:" + pass + "@хост/cam"
		_, err = Dial(relay.Config{URL: raw})
		if err == nil {
			t.Fatal("expected error")
		}
		if strings.Contains(err.Error(), pass) || strings.Contains(err.Error(), raw) {
			t.Fatalf("password leaked: %v", err)
		}
	})

	t.Run("unparsed", func(t *testing.T) {
		raw := "//user:" + pass + "@хост/cam" + string(byte(0x7f))
		_, err := Dial(relay.Config{URL: raw})
		if err == nil {
			t.Fatal("expected error")
		}
		if strings.Contains(err.Error(), pass) || strings.Contains(err.Error(), raw) {
			t.Fatalf("password leaked: %v", err)
		}
	})

	t.Run("query", func(t *testing.T) {
		const passASCII = "s3cret"
		const token = "secret"
		for _, raw := range []string{
			"rtsp://user:" + passASCII + "@127.0.0.1:1/cam?token=" + token,
			"rtmp://user:" + passASCII + "@127.0.0.1:1/live/x?token=" + token,
		} {
			_, err := Dial(relay.Config{URL: raw})
			if err == nil {
				t.Fatal("expected error")
			}
			msg := err.Error()
			if strings.Contains(msg, passASCII) || strings.Contains(msg, token) || strings.Contains(msg, "?") || strings.Contains(msg, "@") {
				t.Fatalf("secret leaked: %q -> %v", raw, err)
			}
			if !strings.Contains(msg, "connect") && !strings.Contains(msg, "connection refused") {
				t.Fatalf("scheme was not dialed: %v", err)
			}
		}
	})
}

func TestRTMPLoopback(t *testing.T) {
	video, err := h264parser.NewCodecDataFromSPSAndPPS(
		[]byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48},
		[]byte{0x68, 0xcb, 0x83, 0xcb, 0x20},
	)
	if err != nil {
		t.Fatal(err)
	}
	audio := codec.NewPCMAlawCodecData()
	codecs := []av.CodecData{video, audio}
	videoPkt := av.Packet{Idx: 0, IsKeyFrame: true, Data: []byte{0, 0, 0, 2, 0x65, 0x88}, Time: 0}
	audioPkt := av.Packet{Idx: 1, Data: bytes.Repeat([]byte{0x55}, 160), Time: 20 * time.Millisecond}

	for _, dropAudio := range []bool{false, true} {
		name := "both"
		if dropAudio {
			name = "no-audio"
		}
		t.Run(name, func(t *testing.T) {
			addr := freeAddr(t)
			go (&rtmp.Server{
				Addr: addr,
				HandlePlay: func(c *rtmp.Conn) {
					defer c.Close()
					if err := c.WriteHeader(codecs); err != nil {
						return
					}
					// The RTMP prober reports codecs only after 20 AV tags
					// when the stream has no FLV header flags.
					for i := 0; i < 20; i++ {
						p := videoPkt
						p.Time = time.Duration(i) * 40 * time.Millisecond
						if err := c.WritePacket(p); err != nil {
							return
						}
						if i == 0 {
							if err := c.WritePacket(audioPkt); err != nil {
								return
							}
						}
					}
				},
			}).ListenAndServe()
			waitListen(t, addr)

			src, err := Dial(relay.Config{
				URL:          "rtmp://" + addr + "/live/test",
				DisableAudio: dropAudio,
			})
			if err != nil {
				t.Fatal(err)
			}
			defer src.Close()

			got := src.Codecs()
			if dropAudio {
				if len(got) != 1 || got[0].Type() != av.H264 {
					t.Fatalf("codecs %v", typesOf(got))
				}
			} else if len(got) != 2 || got[0].Type() != av.H264 || got[1].Type() != av.PCM_ALAW {
				t.Fatalf("codecs %v", typesOf(got))
			}

			var sawVideo, sawAudio bool
			deadline := time.After(2 * time.Second)
			note := func(pkt *av.Packet) {
				if pkt == nil {
					t.Fatal("nil packet")
				}
				if pkt.Idx == 1 || bytes.Equal(pkt.Data, audioPkt.Data) {
					sawAudio = true
				}
				if pkt.Idx == 0 && bytes.Equal(pkt.Data, videoPkt.Data) {
					sawVideo = true
				}
			}
			stopped := false
			for !stopped {
				select {
				case pkt := <-src.Packets():
					note(pkt)
				case sig := <-src.Signals():
					if sig != relay.SignalStop {
						t.Fatalf("signal %d", sig)
					}
					stopped = true
				case <-deadline:
					t.Fatal("source did not stop")
				}
			}
			for {
				select {
				case pkt := <-src.Packets():
					note(pkt)
				default:
					goto checked
				}
			}
		checked:
			if !sawVideo {
				t.Fatal("no video packet")
			}
			if dropAudio && sawAudio {
				t.Fatal("audio leaked")
			}
			if !dropAudio && !sawAudio {
				t.Fatal("audio was dropped")
			}
			src.Close()
		})
	}
}

func typesOf(codecs []av.CodecData) []av.CodecType {
	out := make([]av.CodecType, len(codecs))
	for i, c := range codecs {
		if c != nil {
			out[i] = c.Type()
		}
	}
	return out
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return addr
}

func waitListen(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		c, err := net.DialTimeout("tcp", addr, 20*time.Millisecond)
		if err == nil {
			c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("nothing listening on %s", addr)
}
