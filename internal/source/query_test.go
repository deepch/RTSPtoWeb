package source

import (
	"bufio"
	"fmt"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av/relay"
)

// A DVR can return a track base without the query selecting its channel.
// In compatibility mode, PLAY must retain the aggregate DESCRIBE target when SDP uses control:*.
func TestDVRPlayQuery(t *testing.T) {
	for _, setup := range []time.Duration{0, 3 * time.Second} {
		t.Run(setup.String(), func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			base := "rtsp://" + ln.Addr().String() + "/cam/realmonitor"
			target := base + "?channel=7&subtype=0"
			done := make(chan error, 1)
			go func() { done <- serveDVR(ln, base, target, "") }()
			source, err := RTSPDialer(setup, 0, true)(relay.Config{URL: target})
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			select {
			case err := <-done:
				if err != nil {
					t.Fatal(err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("missing PLAY")
			}
		})
	}
}

func serveDVR(ln net.Listener, base, target, override string) error {
	c, err := ln.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	r := textproto.NewReader(bufio.NewReader(c))
	for {
		line, err := r.ReadLine()
		if err != nil {
			return err
		}
		headers, err := r.ReadMIMEHeader()
		if err != nil {
			return err
		}
		parts := strings.Fields(line)
		if len(parts) != 3 {
			return fmt.Errorf("unexpected line %q", line)
		}
		var extra, sdp string
		switch parts[0] {
		case "OPTIONS":
			extra = "Public: OPTIONS, DESCRIBE, SETUP, PLAY\r\n"
		case "DESCRIBE":
			extra = "Content-Base: " + base + "/\r\nContent-Type: application/sdp\r\n"
			sdp = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=cam\r\nt=0 0\r\na=control:*\r\nm=video 0 RTP/AVP 96\r\na=rtpmap:96 H264/90000\r\na=fmtp:96 packetization-mode=1;sprop-parameter-sets=Z0LAFdoHgj+sBEAAAAMAQAAAB6PFi6g=,aM4PyA==\r\na=control:trackID=0\r\n"
			if override != "" {
				sdp = strings.Replace(sdp, ";sprop-parameter-sets=Z0LAFdoHgj+sBEAAAAMAQAAAB6PFi6g=,aM4PyA==", override, 1)
			}
		case "SETUP":
			extra = "Session: 42\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n"
		case "PLAY":
			if parts[1] != target {
				return fmt.Errorf("unexpected PLAY target %q", parts[1])
			}
			extra = "Session: 42\r\n"
		default:
			return fmt.Errorf("unexpected method %q", parts[0])
		}
		_, err = fmt.Fprintf(c, "RTSP/1.0 200 OK\r\nCSeq: %s\r\n%sContent-Length: %d\r\n\r\n%s", headers.Get("CSeq"), extra, len(sdp), sdp)
		if err == nil && parts[0] == "PLAY" && override != "" {
			for i, nalu := range [][]byte{testSPS, testPPS, {0x65, 0x88, 0x84, 0x00, 0x33}} {
				packet := []byte{'$', 0, 0, byte(12 + len(nalu)), 0x80, 96, 0, byte(i + 1), 0, 0, 0, 1, 0, 0, 0, 1}
				if i == 2 {
					packet[5] |= 0x80
				}
				if _, err = c.Write(append(packet, nalu...)); err != nil {
					return err
				}
			}
		}
		if err != nil || parts[0] == "PLAY" {
			return err
		}
	}
}

func TestCameraWithInBandHeaders(t *testing.T) {
	for _, params := range []string{";sprop-parameter-sets=,", ";sprop-parameter-sets=(null),(null)", ";profile-level-id=42c01e"} {
		t.Run(params, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			target := "rtsp://" + ln.Addr().String() + "/live/"
			done := make(chan error, 1)
			go func() { done <- serveDVR(ln, strings.TrimSuffix(target, "/"), target, params) }()
			source, err := Dial(relay.Config{URL: target})
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if len(source.Codecs()) != 1 {
				t.Fatal("missing video codec")
			}
		})
	}
}
