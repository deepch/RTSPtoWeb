package rtsp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/deepch/vdk/av"
	"github.com/deepch/vdk/codec/h264parser"
)

const (
	testStream  = "550e8400-e29b-41d4-a716-446655440000"
	testChannel = "0"
)

// 640x480 baseline SPS/PPS. The NAL header is included.
var (
	testSPS = []byte{0x67, 0x42, 0xc0, 0x1e, 0xd9, 0x00, 0xa0, 0x3d, 0xa1, 0x00, 0x00, 0x03, 0x00, 0x01, 0x00, 0x00, 0x03, 0x00, 0x32, 0x0f, 0x16, 0x2e, 0x48}
	testPPS = []byte{0x68, 0xcb, 0x83, 0xcb, 0x20}
	testIDR = []byte{0x65, 0x11, 0x22, 0x33, 0x44}
)

func testCodec(t *testing.T) av.CodecData {
	t.Helper()
	codec, err := h264parser.NewCodecDataFromSPSAndPPS(testSPS, testPPS)
	if err != nil {
		t.Fatal(err)
	}
	return codec
}

type memSource struct {
	stream  string
	channel string
	codecs  []av.CodecData
	packet  av.Packet
}

func (m memSource) Codecs(ctx context.Context, stream, channel string) ([]av.CodecData, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if stream != m.stream || channel != m.channel {
		return nil, ErrNotFound
	}
	return m.codecs, nil
}

func (m memSource) Packets(ctx context.Context, stream, channel string) (<-chan av.Packet, error) {
	if stream != m.stream || channel != m.channel {
		return nil, ErrNotFound
	}
	ch := make(chan av.Packet, 1)
	go func() {
		defer close(ch)
		select {
		case <-ctx.Done():
			return
		case ch <- m.packet:
		}
		<-ctx.Done()
	}()
	return ch, nil
}

func avcc(nalus ...[]byte) []byte {
	var b []byte
	for _, nalu := range nalus {
		n := len(nalu)
		b = append(b, byte(n>>24), byte(n>>16), byte(n>>8), byte(n))
		b = append(b, nalu...)
	}
	return b
}

func servePipe(t *testing.T, srv *Server) (*bufio.Reader, io.Writer, <-chan error) {
	t.Helper()
	client, server := net.Pipe()
	errc := make(chan error, 1)
	go func() {
		errc <- srv.ServeConn(server)
	}()
	t.Cleanup(func() { client.Close() })
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return bufio.NewReader(client), client, errc
}

func waitServer(t *testing.T, errc <-chan error) {
	t.Helper()
	select {
	case err := <-errc:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not return")
	}
}

func writeReq(t *testing.T, w io.Writer, req string) {
	t.Helper()
	if _, err := io.WriteString(w, req); err != nil {
		t.Fatal(err)
	}
}

func readRTSP(t *testing.T, r *bufio.Reader) (int, map[string]string, []byte) {
	t.Helper()
	line, err := readLine(r)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	parts := strings.SplitN(line, " ", 3)
	if len(parts) < 2 || parts[0] != "RTSP/1.0" {
		t.Fatalf("status line %q", line)
	}
	status, err := strconv.Atoi(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	hdr := map[string]string{}
	for {
		line, err = readLine(r)
		if err != nil {
			t.Fatal(err)
		}
		if line == "" {
			break
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			t.Fatalf("header %q", line)
		}
		hdr[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	var body []byte
	if v := hdr["content-length"]; v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			t.Fatal(err)
		}
		body = make([]byte, n)
		if _, err := io.ReadFull(r, body); err != nil {
			t.Fatal(err)
		}
	}
	return status, hdr, body
}

func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func readInterleaved(t *testing.T, r *bufio.Reader) (int, []byte) {
	t.Helper()
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		t.Fatal(err)
	}
	if hdr[0] != '$' {
		t.Fatalf("interleaved marker %#x", hdr[0])
	}
	n := int(hdr[2])<<8 | int(hdr[3])
	if n < 12 {
		t.Fatalf("rtp length %d", n)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		t.Fatal(err)
	}
	return int(hdr[1]), payload
}

func streamURL() string {
	return "rtsp://127.0.0.1/" + testStream + "/" + testChannel
}

func TestPipeDescribeSetupPlay(t *testing.T) {
	src := memSource{
		stream:  testStream,
		channel: testChannel,
		codecs:  []av.CodecData{testCodec(t)},
		packet: av.Packet{
			Idx:        0,
			IsKeyFrame: true,
			Time:       time.Second,
			Data:       avcc(testIDR),
		},
	}
	reader, client, errc := servePipe(t, &Server{Source: src})
	base := streamURL()

	writeReq(t, client, "OPTIONS "+base+" RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	status, hdr, _ := readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("OPTIONS %d", status)
	}
	for _, method := range []string{"OPTIONS", "DESCRIBE", "SETUP", "PLAY", "TEARDOWN"} {
		if !strings.Contains(hdr["public"], method) {
			t.Fatalf("Public %q missing %s", hdr["public"], method)
		}
	}

	writeReq(t, client, "DESCRIBE "+base+" RTSP/1.0\r\nCSeq: 2\r\nAccept: application/sdp\r\n\r\n")
	status, hdr, body := readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("DESCRIBE %d", status)
	}
	if hdr["cseq"] != "2" {
		t.Fatalf("CSeq %q", hdr["cseq"])
	}
	if hdr["content-type"] != "application/sdp" {
		t.Fatalf("content type %q", hdr["content-type"])
	}
	sdp := string(body)
	for _, want := range []string{
		"m=video 0 RTP/AVP 96",
		"a=rtpmap:96 H264/90000",
		"packetization-mode=1",
		"profile-level-id=42C01E",
		"sprop-parameter-sets=" + base64.StdEncoding.EncodeToString(testSPS) + "," + base64.StdEncoding.EncodeToString(testPPS),
		"a=control:trackID=0",
	} {
		if !strings.Contains(sdp, want) {
			t.Fatalf("SDP missing %q\n%s", want, sdp)
		}
	}

	writeReq(t, client, "SETUP "+base+"/trackID=0 RTSP/1.0\r\nCSeq: 3\r\nTransport: RTP/AVP/TCP;unicast\r\n\r\n")
	status, _, _ = readRTSP(t, reader)
	if status != 461 {
		t.Fatalf("SETUP without interleaved %d", status)
	}

	writeReq(t, client, "SETUP "+base+"/trackID=0 RTSP/1.0\r\nCSeq: 4\r\nTransport: RTP/AVP;unicast;client_port=8000-8001\r\n\r\n")
	status, _, _ = readRTSP(t, reader)
	if status != 461 {
		t.Fatalf("SETUP udp %d", status)
	}

	writeReq(t, client, "SETUP "+base+"/trackID=0 RTSP/1.0\r\nCSeq: 5\r\nTransport: RTP/AVP/TCP;unicast;interleaved=0-1\r\n\r\n")
	status, hdr, _ = readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("SETUP interleaved %d", status)
	}
	if !strings.Contains(hdr["transport"], "interleaved=0-1") {
		t.Fatalf("transport %q", hdr["transport"])
	}
	session := sessionID(hdr["session"])
	if session == "" {
		t.Fatal("missing session")
	}

	writeReq(t, client, "PLAY "+base+" RTSP/1.0\r\nCSeq: 6\r\nSession: "+session+"\r\nRange: npt=0.000-\r\n\r\n")
	status, hdr, _ = readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("PLAY %d", status)
	}
	if hdr["cseq"] != "6" || sessionID(hdr["session"]) != session {
		t.Fatalf("PLAY headers %+v", hdr)
	}

	channel, rtp := readInterleaved(t, reader)
	if channel != 0 {
		t.Fatalf("channel %d", channel)
	}
	if rtp[0]>>6 != 2 {
		t.Fatalf("rtp version %#x", rtp[0])
	}
	if rtp[1]&0x7f != 96 {
		t.Fatalf("payload type %d", rtp[1]&0x7f)
	}
	if rtp[1]&0x80 == 0 {
		t.Fatal("marker not set")
	}
	if !bytes.Equal(rtp[12:], testIDR) {
		t.Fatalf("nalu %x", rtp[12:])
	}
	// 90 kHz, one second.
	ts := uint32(rtp[4])<<24 | uint32(rtp[5])<<16 | uint32(rtp[6])<<8 | uint32(rtp[7])
	if ts != 90000 {
		t.Fatalf("timestamp %d", ts)
	}

	writeReq(t, client, "TEARDOWN "+base+" RTSP/1.0\r\nCSeq: 7\r\nSession: "+session+"\r\n\r\n")
	status, hdr, _ = readRTSP(t, reader)
	if status != 200 || hdr["cseq"] != "7" {
		t.Fatalf("TEARDOWN %d %+v", status, hdr)
	}
	waitServer(t, errc)
}

func TestSetupInterleavedWithoutTCP(t *testing.T) {
	src := memSource{stream: testStream, channel: testChannel, codecs: []av.CodecData{testCodec(t)}}
	reader, client, errc := servePipe(t, &Server{Source: src})
	base := streamURL()
	writeReq(t, client, "SETUP "+base+"/trackID=0 RTSP/1.0\r\nCSeq: 1\r\nTransport: RTP/AVP;unicast;interleaved=0-1\r\n\r\n")
	status, _, _ := readRTSP(t, reader)
	if status != 461 {
		t.Fatalf("SETUP RTP/AVP interleaved %d", status)
	}
	writeReq(t, client, "TEARDOWN "+base+" RTSP/1.0\r\nCSeq: 2\r\n\r\n")
	status, _, _ = readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("TEARDOWN %d", status)
	}
	waitServer(t, errc)
}

func TestDescribeContentBaseOmitsPassword(t *testing.T) {
	src := memSource{stream: testStream, channel: testChannel, codecs: []av.CodecData{testCodec(t)}}
	reader, client, errc := servePipe(t, &Server{Source: src})
	raw := "rtsp://user:s3cret@127.0.0.1/" + testStream + "/" + testChannel + "?token=abc#frag"
	writeReq(t, client, "DESCRIBE "+raw+" RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	status, hdr, body := readRTSP(t, reader)
	if status != 200 || !bytes.Contains(body, []byte("H264/90000")) {
		t.Fatalf("DESCRIBE %d\n%s", status, body)
	}
	base := hdr["content-base"]
	if strings.Contains(base, "s3cret") || strings.Contains(base, "user") {
		t.Fatalf("Content-Base %q", base)
	}
	want := "rtsp://127.0.0.1/" + testStream + "/" + testChannel + "/"
	if base != want {
		t.Fatalf("Content-Base %q", base)
	}
	writeReq(t, client, "TEARDOWN "+raw+" RTSP/1.0\r\nCSeq: 2\r\n\r\n")
	status, _, _ = readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("TEARDOWN %d", status)
	}
	waitServer(t, errc)
}

func TestTokenBackendUnauthorized(t *testing.T) {
	var got tokenRequest
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method %s", r.Method)
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("json: %v", err)
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"status":"0"}`))
	}))
	defer backend.Close()

	src := memSource{stream: testStream, channel: testChannel, codecs: []av.CodecData{testCodec(t)}}
	reader, client, errc := servePipe(t, &Server{
		Source:     src,
		Authorizer: TokenBackend{URL: backend.URL},
	})
	writeReq(t, client, "DESCRIBE "+streamURL()+"?token=nope RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	status, hdr, _ := readRTSP(t, reader)
	if status != 401 {
		t.Fatalf("status %d", status)
	}
	if hdr["cseq"] != "1" {
		t.Fatalf("CSeq %q", hdr["cseq"])
	}
	if got.Proto != "RTSP" || got.Stream != testStream || got.Channel != testChannel || got.Token != "nope" {
		t.Fatalf("backend request %+v", got)
	}
	waitServer(t, errc)
}

func TestTokenBackendAllows(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"1"}`))
	}))
	defer backend.Close()

	src := memSource{stream: testStream, channel: testChannel, codecs: []av.CodecData{testCodec(t)}}
	reader, client, errc := servePipe(t, &Server{
		Source:     src,
		Authorizer: TokenBackend{URL: backend.URL},
	})
	writeReq(t, client, "DESCRIBE "+streamURL()+"?token=yes RTSP/1.0\r\nCSeq: 3\r\n\r\n")
	status, _, body := readRTSP(t, reader)
	if status != 200 || !bytes.Contains(body, []byte("H264/90000")) {
		t.Fatalf("DESCRIBE %d\n%s", status, body)
	}
	writeReq(t, client, "TEARDOWN "+streamURL()+"?token=yes RTSP/1.0\r\nCSeq: 4\r\n\r\n")
	status, _, _ = readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("TEARDOWN %d", status)
	}
	waitServer(t, errc)
}

func TestTokenBackendRedirectUnauthorized(t *testing.T) {
	followed := false
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"1"}`))
	}))
	defer sink.Close()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer backend.Close()

	src := memSource{stream: testStream, channel: testChannel, codecs: []av.CodecData{testCodec(t)}}
	reader, client, errc := servePipe(t, &Server{
		Source:     src,
		Authorizer: TokenBackend{URL: backend.URL},
	})
	writeReq(t, client, "DESCRIBE "+streamURL()+"?token=yes RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	status, _, _ := readRTSP(t, reader)
	if status != 401 {
		t.Fatalf("status %d", status)
	}
	if followed {
		t.Fatal("token backend followed 307")
	}
	waitServer(t, errc)
}

func TestTokenBackendCustomClientRedirectUnauthorized(t *testing.T) {
	followed := false
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		followed = true
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"1"}`))
	}))
	defer sink.Close()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL, http.StatusTemporaryRedirect)
	}))
	defer backend.Close()

	httpClient := &http.Client{Timeout: time.Second}
	src := memSource{stream: testStream, channel: testChannel, codecs: []av.CodecData{testCodec(t)}}
	reader, client, errc := servePipe(t, &Server{
		Source: src,
		Authorizer: TokenBackend{
			URL:  backend.URL,
			HTTP: httpClient,
		},
	})
	writeReq(t, client, "DESCRIBE "+streamURL()+"?token=yes RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	status, _, _ := readRTSP(t, reader)
	if status != 401 {
		t.Fatalf("status %d", status)
	}
	if followed {
		t.Fatal("token backend followed 307")
	}
	if httpClient.CheckRedirect != nil {
		t.Fatal("caller client CheckRedirect was set")
	}
	waitServer(t, errc)
}

func TestStreamNotFound(t *testing.T) {
	src := memSource{stream: testStream, channel: testChannel, codecs: []av.CodecData{testCodec(t)}}
	reader, client, errc := servePipe(t, &Server{Source: src})
	writeReq(t, client, "OPTIONS rtsp://127.0.0.1/missing/0 RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	status, _, _ := readRTSP(t, reader)
	if status != 404 {
		t.Fatalf("status %d", status)
	}
	waitServer(t, errc)
}

func TestOptionsStar(t *testing.T) {
	src := memSource{}
	reader, client, errc := servePipe(t, &Server{Source: src})
	writeReq(t, client, "OPTIONS * RTSP/1.0\r\nCSeq: 1\r\n\r\n")
	status, hdr, _ := readRTSP(t, reader)
	if status != 200 || !strings.Contains(hdr["public"], "PLAY") {
		t.Fatalf("OPTIONS * %d %q", status, hdr["public"])
	}
	writeReq(t, client, "TEARDOWN * RTSP/1.0\r\nCSeq: 2\r\n\r\n")
	status, _, _ = readRTSP(t, reader)
	if status != 200 {
		t.Fatalf("TEARDOWN * %d", status)
	}
	waitServer(t, errc)
}

func TestH264FUReassembly(t *testing.T) {
	nalu := make([]byte, 2500)
	nalu[0] = 0x65
	for i := 1; i < len(nalu); i++ {
		nalu[i] = byte(i)
	}
	var seq uint16 = 7
	pkts := packetizeH264(nalu, 96, &seq, 90000, 99)
	if len(pkts) < 2 {
		t.Fatalf("fragments %d", len(pkts))
	}
	var got []byte
	for i, pkt := range pkts {
		if pkt[0]>>6 != 2 {
			t.Fatalf("version %#x", pkt[0])
		}
		pl := pkt[12:]
		if pl[0]&0x1f != 28 {
			t.Fatalf("nal type %d", pl[0]&0x1f)
		}
		start := pl[1]&0x80 != 0
		end := pl[1]&0x40 != 0
		if i == 0 && !start {
			t.Fatal("first fragment is not the start")
		}
		if i == len(pkts)-1 && !end {
			t.Fatal("last fragment is not the end")
		}
		if start {
			got = append(got, (pl[0]&0xe0)|(pl[1]&0x1f))
		}
		got = append(got, pl[2:]...)
		marker := pkt[1]&0x80 != 0
		if marker != (i == len(pkts)-1) {
			t.Fatalf("marker on fragment %d", i)
		}
	}
	if !bytes.Equal(got, nalu) {
		t.Fatalf("reassembled %d bytes", len(got))
	}
}

func TestH265FUReassembly(t *testing.T) {
	nalu := make([]byte, 2000)
	nalu[0] = 0x02
	nalu[1] = 0x01
	for i := 2; i < len(nalu); i++ {
		nalu[i] = byte(i)
	}
	var seq uint16
	pkts := packetizeH265(nalu, 96, &seq, 0, 1)
	if len(pkts) < 2 {
		t.Fatalf("fragments %d", len(pkts))
	}
	var got []byte
	for i, pkt := range pkts {
		pl := pkt[12:]
		nalType := (pl[0] >> 1) & 0x3f
		if nalType != 49 {
			t.Fatalf("fu type %d", nalType)
		}
		start := pl[2]&0x80 != 0
		end := pl[2]&0x40 != 0
		if start {
			header := []byte{(pl[2] & 0x3f) << 1, pl[1]}
			if pl[0]&0x80 != 0 {
				header[0] |= 0x80
			}
			if pl[0]&0x01 != 0 {
				header[0] |= 0x01
			}
			got = append(got, header...)
		}
		got = append(got, pl[3:]...)
		if (pkt[1]&0x80 != 0) != (i == len(pkts)-1 && end) {
			t.Fatalf("marker fragment %d", i)
		}
	}
	if !bytes.Equal(got, nalu) {
		t.Fatalf("reassembled %d bytes, want %d", len(got), len(nalu))
	}
}

func TestAACHeaders(t *testing.T) {
	frame := []byte{0x11, 0x22, 0x33, 0x44}
	var seq uint16 = 1
	pkts := packetizeAAC(frame, 97, &seq, 0, 5)
	if len(pkts) != 1 {
		t.Fatalf("packets %d", len(pkts))
	}
	pl := pkts[0][12:]
	want := []byte{0x00, 0x10, 0x00, byte(len(frame) << 3), 0x11, 0x22, 0x33, 0x44}
	if !bytes.Equal(pl, want) {
		t.Fatalf("payload %x", pl)
	}
	if pkts[0][1]&0x80 == 0 {
		t.Fatal("marker")
	}
}
