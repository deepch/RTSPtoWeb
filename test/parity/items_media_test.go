//go:build parity

package parity

import (
	"bytes"
	"fmt"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gobwas/ws"
)

var codecStrRe = regexp.MustCompile(`^(avc1|hvc1|hev1)\.[0-9A-Za-z.]+`)

// readMSEStart reads the codec message and the init segment.
func readMSEStart(t *testing.T, c *MSEClient) (codec string, init []byte) {
	t.Helper()
	e, err := c.NextData(15 * time.Second)
	if err != nil {
		t.Fatalf("first MSE message: %v", err)
	}
	if len(e.Payload) < 2 || e.Payload[0] != 9 {
		t.Fatalf("first message must be byte 9 + codecs, got % x", e.Payload[:min(16, len(e.Payload))])
	}
	codec = string(e.Payload[1:])
	if !codecStrRe.MatchString(codec) {
		t.Errorf("codec string %q", codec)
	}
	e, err = c.NextData(5 * time.Second)
	if err != nil {
		t.Fatalf("init message: %v", err)
	}
	if !hasBox(e.Payload, "ftyp") || !hasBox(e.Payload, "moov") {
		t.Fatalf("second message is not an init segment (ftyp+moov): box %q", boxType(e.Payload))
	}
	return codec, e.Payload
}

func readMSEFragments(t *testing.T, c *MSEClient, d time.Duration) [][]byte {
	t.Helper()
	var out [][]byte
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		e, err := c.NextData(time.Until(end) + 100*time.Millisecond)
		if err != nil {
			break
		}
		out = append(out, e.Payload)
	}
	return out
}

func checkMSEStream(t *testing.T, s *Server, path, wantPrefix, wantCodec string) {
	t.Helper()
	c, err := dialMSE(t, s.Base, path, true)
	if err != nil {
		t.Fatal(err)
	}
	codec, init := readMSEStart(t, c)
	if !strings.HasPrefix(codec, wantPrefix) && !(wantPrefix == "hvc1" && strings.HasPrefix(codec, "hev1")) {
		t.Errorf("codec string %q, want %s.*", codec, wantPrefix)
	}
	frags := readMSEFragments(t, c, 3*time.Second)
	if len(frags) < 3 {
		t.Fatalf("only %d fragments in 3 s", len(frags))
	}
	all := append([]byte{}, init...)
	for i, f := range frags {
		if !hasBox(f, "moof") || !hasBox(f, "mdat") {
			t.Fatalf("fragment %d is not moof+mdat (box %q)", i, boxType(f))
		}
		all = append(all, f...)
	}
	p := ffprobeBytes(t, "mse.mp4", all)
	if !p.hasCodec(wantCodec) || !strings.Contains(p.Format, "mp4") {
		t.Errorf("ffprobe of init+fragments: %+v, want %s in mp4", p, wantCodec)
	}
}

// item07: MSE message order, ping every 0.5 s, 10 s timeouts.
func item07MSE(t *testing.T) {
	t.Parallel()
	s, _ := liveServer(t)
	const path = "/stream/live/channel/0/mse?uuid=live&channel=0"

	t.Run("h264_codec_init_fragments", func(t *testing.T) {
		t.Parallel()
		checkMSEStream(t, s, path, "avc1", "h264")
	})
	t.Run("h265_codec_init_fragments", func(t *testing.T) {
		t.Parallel()
		s := rtspServer(t, "h265")
		checkMSEStream(t, s, "/stream/cam/channel/0/mse", "hvc1", "hevc")
	})
	t.Run("ping_every_500ms", func(t *testing.T) {
		t.Parallel()
		c, err := dialMSE(t, s.Base, path, true)
		if err != nil {
			t.Fatal(err)
		}
		var pings []time.Time
		end := time.After(4 * time.Second)
	loop:
		for {
			select {
			case e, ok := <-c.Events:
				if !ok || e.EOF || e.Op == ws.OpClose {
					break loop
				}
				if e.Op == ws.OpPing {
					pings = append(pings, e.At)
				}
			case <-end:
				break loop
			}
		}
		if len(pings) < 5 {
			t.Fatalf("%d pings in 4 s, want ~8", len(pings))
		}
		var gaps []time.Duration
		for i := 1; i < len(pings); i++ {
			gaps = append(gaps, pings[i].Sub(pings[i-1]))
		}
		sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
		if med := gaps[len(gaps)/2]; med < 300*time.Millisecond || med > 800*time.Millisecond {
			t.Errorf("median ping gap %v, want ~500ms", med)
		}
	})
	t.Run("closed_10s_without_pong", func(t *testing.T) {
		t.Parallel()
		c, err := dialMSE(t, s.Base, path, false)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		closedAt := waitClosed(c, 25*time.Second)
		if closedAt.IsZero() {
			t.Fatal("socket still open 25 s without pongs")
		}
		if d := closedAt.Sub(start); d < 8*time.Second || d > 14*time.Second {
			t.Errorf("closed after %v without pongs, want ~10 s", d)
		}
	})
	t.Run("open_with_pongs", func(t *testing.T) {
		t.Parallel()
		c, err := dialMSE(t, s.Base, path, true)
		if err != nil {
			t.Fatal(err)
		}
		if at := waitClosed(c, 14*time.Second); !at.IsZero() {
			t.Fatalf("closed after %v although pongs were sent", at.Sub(c.start))
		}
	})
	t.Run("closed_10s_without_video", func(t *testing.T) {
		t.Parallel()
		s, src := liveServer(t)
		c, err := dialMSE(t, s.Base, path, true)
		if err != nil {
			t.Fatal(err)
		}
		readMSEStart(t, c)
		readMSEFragments(t, c, time.Second)
		src.Pause()
		paused := time.Now()
		closedAt := waitClosed(c, 30*time.Second)
		if closedAt.IsZero() {
			t.Fatal("socket open 30 s after the source stopped")
		}
		if d := closedAt.Sub(paused); d > 16*time.Second {
			t.Errorf("closed %v after the source stopped, want ~10 s", d)
		}
	})
	t.Run("missing_stream_no_data", func(t *testing.T) {
		t.Parallel()
		c, err := dialMSE(t, s.Base, "/stream/zz/channel/0/mse", true)
		if err != nil {
			return // refused at handshake: fine in both modes
		}
		if _, err := c.NextData(3 * time.Second); err == nil {
			t.Errorf("data sent for a missing stream")
		}
	})
}

// waitClosed drains events until EOF/close; returns zero time on timeout.
func waitClosed(c *MSEClient, d time.Duration) time.Time {
	end := time.After(d)
	for {
		select {
		case e, ok := <-c.Events:
			if !ok {
				return time.Now()
			}
			if e.EOF || e.Op == ws.OpClose {
				return e.At
			}
		case <-end:
			return time.Time{}
		}
	}
}

var candRe = regexp.MustCompile(`(?m)^a=candidate:\S+ \d+ (?i:udp) \d+ (\S+) (\d+) typ (\S+)`)

// item08: WebRTC — base64 SDP in form field data; ICE and ports from config.
func item08WebRTC(t *testing.T) {
	t.Parallel()
	min, max := freeUDPRange(t, 20)
	s, _ := liveServer(t, func(c Config) {
		c.Server()["webrtc_port_min"] = min
		c.Server()["webrtc_port_max"] = max
		c.Server()["ice_servers"] = []string{}
	})
	t.Run("answer_and_media", func(t *testing.T) {
		r := startWebRTC(t, s.Base, "/stream/live/channel/0/webrtc?uuid=live&channel=0")
		if r.Code != 200 || r.AnswerSDP == "" {
			t.Fatalf("POST webrtc: %d %q", r.Code, r.Body)
		}
		if !strings.Contains(strings.ToUpper(r.AnswerSDP), "H264") {
			t.Errorf("answer has no H264:\n%s", r.AnswerSDP)
		}
		cands := candRe.FindAllStringSubmatch(r.AnswerSDP, -1)
		if len(cands) == 0 {
			t.Fatalf("answer has no UDP candidates (answer must carry them, no trickle):\n%s", r.AnswerSDP)
		}
		for _, c := range cands {
			p, _ := strconv.Atoi(c[2])
			if c[3] == "host" && (p < min || p > max) {
				t.Errorf("host candidate port %d outside webrtc_port_min..max %d..%d", p, min, max)
			}
		}
		if !r.WaitKey(15 * time.Second) {
			t.Fatalf("no H.264 key frame over WebRTC within 15 s")
		}
	})
	t.Run("ice_candidates_from_config", func(t *testing.T) {
		s, _ := liveServer(t, func(c Config) {
			c.Server()["ice_candidates"] = []string{"10.11.12.13"}
		})
		r := startWebRTC(t, s.Base, "/stream/live/channel/0/webrtc")
		if r.Code != 200 {
			t.Fatalf("POST webrtc: %d %q", r.Code, r.Body)
		}
		if !strings.Contains(r.AnswerSDP, "10.11.12.13") {
			t.Errorf("answer does not announce ice_candidates IP:\n%s", r.AnswerSDP)
		}
	})
	t.Run("bad_offer_400", func(t *testing.T) {
		v := url.Values{"data": {"not base64 at all"}}
		r := doReq(t, "POST", s.Base+"/stream/live/channel/0/webrtc", nil)
		_ = r
		req := s.Do("POST", "/stream/live/channel/0/webrtc", []byte(v.Encode()), "Content-Type", "application/x-www-form-urlencoded")
		if req.Code != 400 {
			t.Errorf("bad offer: %d, want 400: %s", req.Code, req.Body)
		}
		if st, _, ok := req.Envelope(); !ok || st != 0 {
			t.Errorf("bad offer body: %s", req.Body)
		}
		checkErrorEnvelope(t, "bad offer", req.Code, req.Header.Get("Content-Type"), req.Body)
	})
}

// issue565: the first video frame arrives quickly (GOP cache, no full ICE wait).
func issue565WebRTCFirstFrame(t *testing.T) {
	t.Parallel()
	s, _ := liveServer(t)
	time.Sleep(3 * time.Second) // let the GOP cache fill
	var worst time.Duration
	for i := 0; i < 3; i++ {
		r := startWebRTC(t, s.Base, "/stream/live/channel/0/webrtc")
		if r.Code != 200 {
			t.Fatalf("POST webrtc: %d %q", r.Code, r.Body)
		}
		if !r.WaitKey(15 * time.Second) {
			t.Fatal("no key frame within 15 s")
		}
		r.statesMu.Lock()
		d := r.FirstKey.Sub(r.PostAt)
		r.statesMu.Unlock()
		t.Logf("attempt %d: first key frame %v after POST", i, d)
		if d > worst {
			worst = d
		}
		// spread the attempts over the GOP
		time.Sleep(sourceGOP / 3)
	}
	if worst > webrtcFirstFrameMax {
		t.Errorf("first key frame up to %v after POST, want ≤ %v (Table 10)", worst, webrtcFirstFrameMax)
	}
}

var mapRe = regexp.MustCompile(`#EXT-X-MAP:URI="([^"]+)"`)
var mediaSeqRe = regexp.MustCompile(`#EXT-X-MEDIA-SEQUENCE:(\d+)`)

// item09: HLS (≥5 segments, wait up to 40 s) and HLS-LL (init, parts,
// blocking reload).
func item09HLS(t *testing.T) {
	t.Parallel()
	s, _ := liveServer(t)
	base := s.Base + "/stream/live/channel/0/"

	t.Run("hls_five_segments", func(t *testing.T) {
		t.Parallel()
		pl := base + "hls/live/index.m3u8"
		r := doReq(t, "GET", pl, nil)
		if r.Code != 200 {
			t.Fatalf("playlist: %d %s", r.Code, r.Body)
		}
		if ct := strings.ToLower(r.Header.Get("Content-Type")); !strings.Contains(ct, "mpegurl") {
			t.Errorf("Content-Type %q", ct)
		}
		segs, _ := playlistURIs(string(r.Body))
		if len(segs) < 5 {
			t.Fatalf("%d segments in first playlist, want ≥5:\n%s", len(segs), r.Body)
		}
		var data []byte
		if m := mapRe.FindStringSubmatch(string(r.Body)); m != nil {
			init := doReq(t, "GET", resolve(pl, m[1]), nil)
			if init.Code != 200 {
				t.Fatalf("init: %d", init.Code)
			}
			data = append(data, init.Body...)
		}
		seg := doReq(t, "GET", resolve(pl, segs[len(segs)-1]), nil)
		if seg.Code != 200 || len(seg.Body) == 0 {
			t.Fatalf("segment: %d len %d", seg.Code, len(seg.Body))
		}
		data = append(data, seg.Body...)
		p := ffprobeBytes(t, "seg.bin", data)
		if p.Format != hlsSegmentFormat || !p.hasCodec("h264") {
			t.Errorf("segment probe %+v, want format %q with h264 (Table 7)", p, hlsSegmentFormat)
		}
	})
	t.Run("hls_wait_40s_without_segments", func(t *testing.T) {
		t.Parallel()
		cfg := newConfig(t)
		cfg.AddStream("dead", "dead", map[string]map[string]any{"0": {"url": deadURL, "on_demand": false}})
		s := startServer(t, cfg)
		r := doReq(t, "GET", s.Base+"/stream/dead/channel/0/hls/live/index.m3u8", nil)
		want := expectCodes("hls_no_segments")
		if !want.has(r.Code) {
			t.Errorf("HLS without segments: %d, want %v (Table 1): %s", r.Code, want, r.Body)
		}
		checkErrorEnvelope(t, "HLS without segments", r.Code, r.Header.Get("Content-Type"), r.Body)
		if r.Dur > 45*time.Second {
			t.Errorf("answered after %v, want ≤ 40 s", r.Dur)
		}
		if isMaster() && r.Dur < 35*time.Second {
			t.Errorf("master answered after %v, want the 40 s wait", r.Dur)
		}
	})
	t.Run("hlsll_init_parts_segments", func(t *testing.T) {
		t.Parallel()
		pl := base + "hlsll/live/index.m3u8"
		var body string
		if !eventually(30*time.Second, func() bool {
			r := doReqNoFatal(pl)
			body = string(r.Body)
			segs, parts := playlistURIs(body)
			return r.Code == 200 && len(segs) > 0 && len(parts) > 0
		}) {
			t.Fatalf("no HLS-LL segments and parts:\n%s", body)
		}
		for _, tag := range []string{"#EXT-X-MAP", "#EXT-X-PART-INF", "CAN-BLOCK-RELOAD=YES"} {
			if !strings.Contains(body, tag) {
				t.Errorf("playlist lacks %s", tag)
			}
		}
		m := mapRe.FindStringSubmatch(body)
		if m == nil {
			t.Fatal("no EXT-X-MAP")
		}
		init := doReq(t, "GET", resolve(pl, m[1]), nil)
		if init.Code != 200 || !hasBox(init.Body, "ftyp") || !hasBox(init.Body, "moov") {
			t.Fatalf("init: %d box %q", init.Code, boxType(init.Body))
		}
		segs, parts := playlistURIs(body)
		part := doReq(t, "GET", resolve(pl, parts[len(parts)-1]), nil)
		if part.Code != 200 || !hasBox(part.Body, "moof") {
			t.Errorf("part: %d box %q", part.Code, boxType(part.Body))
		}
		seg := doReq(t, "GET", resolve(pl, segs[len(segs)-1]), nil)
		if seg.Code != 200 || !hasBox(seg.Body, "moof") {
			t.Fatalf("segment: %d box %q", seg.Code, boxType(seg.Body))
		}
		p := ffprobeBytes(t, "ll.mp4", append(append([]byte{}, init.Body...), seg.Body...))
		if !p.hasCodec("h264") || !strings.Contains(p.Format, "mp4") {
			t.Errorf("init+segment probe %+v", p)
		}
	})
	t.Run("hlsll_blocking_reload", func(t *testing.T) {
		t.Parallel()
		pl := base + "hlsll/live/index.m3u8"
		var body string
		eventually(30*time.Second, func() bool {
			body = string(doReqNoFatal(pl).Body)
			segs, parts := playlistURIs(body)
			return len(segs) > 0 && len(parts) > 0
		})
		// three rounds of: the next part, then the first part of the next segment
		for round := 0; round < 3; round++ {
			for _, ahead := range []string{"next_part", "next_segment"} {
				body = string(doReq(t, "GET", pl, nil).Body)
				msn, part := nextPart(body)
				if ahead == "next_segment" {
					msn, part = msn+1, 0
				}
				u := fmt.Sprintf("%s?_HLS_msn=%d&_HLS_part=%d", pl, msn, part)
				r := doReq(t, "GET", u, nil)
				got := r.Code == 200 && hasPart(string(r.Body), msn, part)
				t.Logf("round %d %s msn=%d part=%d: HTTP %d after %v, contains requested part=%v", round, ahead, msn, part, r.Code, r.Dur, got)
				if want := hlsllBlockingReload[ahead]; got != want {
					t.Errorf("%s: blocking reload delivered the requested part=%v, want %v (Table 7): %q", ahead, got, want, tail(string(r.Body), 300))
				}
			}
		}
	})
}

// nextPart returns the (msn, part) of the first part not yet in the playlist.
func nextPart(body string) (int, int) {
	seq := 0
	if m := mediaSeqRe.FindStringSubmatch(body); m != nil {
		seq, _ = strconv.Atoi(m[1])
	}
	segs := 0
	partsAfter := 0
	for _, l := range strings.Split(strings.ReplaceAll(body, "\r", ""), "\n") {
		switch {
		case strings.HasPrefix(l, "#EXT-X-PART:"):
			partsAfter++
		case l != "" && !strings.HasPrefix(l, "#"):
			segs++
			partsAfter = 0
		}
	}
	return seq + segs, partsAfter
}

// hasPart reports whether the playlist lists part `part` of segment `msn`.
func hasPart(body string, msn, part int) bool {
	m2, p2 := nextPart(body)
	return m2 > msn || (m2 == msn && p2 > part)
}

// issue415: no HLS session without a request; closed after idle.
func issue415HLSLazy(t *testing.T) {
	t.Parallel()
	s, _ := liveServer(t)
	time.Sleep(8 * time.Second) // a master channel has ≥5 segments by now
	pl := s.Base + "/stream/live/channel/0/hls/live/index.m3u8"
	r := doReq(t, "GET", pl, nil)
	if r.Code != 200 {
		t.Fatalf("playlist: %d", r.Code)
	}
	t.Logf("first playlist after %v", r.Dur)
	if hlsLazySession {
		if r.Dur < 2*time.Second {
			t.Errorf("first playlist in %v: segments existed before any request (Table 7, #415)", r.Dur)
		}
	} else if r.Dur > 2*time.Second {
		t.Errorf("master first playlist took %v; master packages HLS all the time", r.Dur)
	}
	if !hlsLazySession {
		return
	}
	time.Sleep(hlsIdleClose + 10*time.Second)
	r = doReq(t, "GET", pl, nil)
	t.Logf("playlist after idle: %v", r.Dur)
	if r.Dur < 2*time.Second {
		t.Errorf("playlist after %v idle came in %v: session was not closed (#415)", hlsIdleClose+10*time.Second, r.Dur)
	}
}

// item10: RTSP restream from rtsp_port (master) — removed in refactor.
func item10RTSPRestream(t *testing.T) {
	t.Parallel()
	rtspPort := freePort(t)
	be := newTokenBackend(t)
	edit := func(c Config) {
		c.Server()["rtsp_port"] = fmt.Sprintf("127.0.0.1:%d", rtspPort)
	}
	if !rtspRestream {
		cfg := newConfig(t)
		edit(cfg)
		s := startServer(t, cfg)
		time.Sleep(time.Second)
		if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", rtspPort), time.Second); err == nil {
			c.Close()
			t.Errorf("rtsp_port %d is listening; the RTSP server should be gone (Table 9)", rtspPort)
		}
		if !logHasWarningFor(s.Logs(), "rtsp_port") {
			t.Errorf("no warning for rtsp_port")
		}
		t.Skip("RTSP restream intentionally removed (plan 0.1: no RTSP server in vdk; doc/issues.md)")
	}
	s := rtspServer(t, "h264", edit)
	u := fmt.Sprintf("rtsp://127.0.0.1:%d/cam/0", rtspPort)
	out, err := exec.Command("ffprobe", "-v", "error", "-rtsp_transport", "tcp", "-show_entries", "stream=codec_name", "-of", "csv=p=0", u).CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("h264")) {
		t.Fatalf("ffprobe %s: %v\n%s", u, err, out)
	}
	_ = s
	t.Run("token", func(t *testing.T) {
		s := rtspServer(t, "h264", func(c Config) {
			port := freePort(t)
			c.Server()["rtsp_port"] = fmt.Sprintf("127.0.0.1:%d", port)
			c.Server()["token"] = map[string]any{"enable": true, "backend": be.URL}
		})
		addr := s.cfgRTSP()
		probe := func(tok string) bool {
			u := fmt.Sprintf("rtsp://%s/cam/0?token=%s", addr, tok)
			out, err := exec.Command("ffprobe", "-v", "error", "-rtsp_transport", "tcp", "-show_entries", "stream=codec_name", "-of", "csv=p=0", u).CombinedOutput()
			return err == nil && bytes.Contains(out, []byte("h264"))
		}
		if !probe("good-rtsp") {
			t.Errorf("good token refused on RTSP")
		}
		if probe("bad-rtsp") {
			t.Errorf("bad token served on RTSP")
		}
		if r, ok := be.find("bad-rtsp"); !ok || r.Proto != "RTSP" {
			t.Errorf("backend request for RTSP: %+v %v", r, ok)
		}
	})
}

// cfgRTSP reads rtsp_port back from the config file.
func (s *Server) cfgRTSP() string {
	m, _ := s.ReadConfig()
	return m["server"].(map[string]any)["rtsp_port"].(string)
}
