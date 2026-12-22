//go:build parity

package parity

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// Test sources are synthetic: ffmpeg's testsrc2. GOP is one second so HLS
// segments and key frames come quickly.
const (
	sourceFPS = 25
	sourceGOP = time.Second
)

func x264Args() []string {
	return []string{"-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency",
		"-profile:v", "baseline", "-pix_fmt", "yuv420p",
		"-g", fmt.Sprint(sourceFPS), "-keyint_min", fmt.Sprint(sourceFPS), "-sc_threshold", "0", "-bf", "0"}
}

func x265Args() []string {
	return []string{"-c:v", "libx265", "-preset", "ultrafast", "-tune", "zerolatency", "-pix_fmt", "yuv420p",
		"-x265-params", fmt.Sprintf("keyint=%d:min-keyint=%d:scenecut=0:bframes=0:log-level=error", sourceFPS, sourceFPS)}
}

func lavfiVideo() []string {
	return []string{"-re", "-f", "lavfi", "-i", fmt.Sprintf("testsrc2=size=320x240:rate=%d", sourceFPS)}
}

// ---------------------------------------------------------------------------
// RTMP source: ffmpeg as an RTMP server (-f flv -listen 1). One reader at a
// time; ffmpeg is restarted after each reader leaves so the server can
// reconnect. Pause/Resume emulate a camera that goes away.
// ---------------------------------------------------------------------------

type RTMPSource struct {
	URL    string
	t      testing.TB
	mu     sync.Mutex
	cmd    *exec.Cmd
	paused bool
	stop   chan struct{}
	wg     sync.WaitGroup
	starts int
}

func startRTMPSource(t testing.TB) *RTMPSource {
	t.Helper()
	requireTool(t, "ffmpeg")
	port := freePort(t)
	s := &RTMPSource{URL: fmt.Sprintf("rtmp://127.0.0.1:%d/live/test", port), t: t, stop: make(chan struct{})}
	s.wg.Add(1)
	go s.loop()
	t.Cleanup(s.Close)
	// wait for ffmpeg to listen
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if !eventually(10*time.Second, func() bool {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			// a bare connect makes ffmpeg fail the handshake and restart, fine
			c.Close()
			return true
		}
		return false
	}) {
		t.Fatal("rtmp source did not start")
	}
	time.Sleep(500 * time.Millisecond)
	return s
}

func (s *RTMPSource) loop() {
	defer s.wg.Done()
	for {
		select {
		case <-s.stop:
			return
		default:
		}
		s.mu.Lock()
		if s.paused {
			s.mu.Unlock()
			time.Sleep(100 * time.Millisecond)
			continue
		}
		args := []string{"-hide_banner", "-loglevel", "error", "-nostdin"}
		args = append(args, lavfiVideo()...)
		args = append(args, x264Args()...)
		args = append(args, "-an", "-f", "flv", "-listen", "1", s.URL)
		cmd := exec.Command("ffmpeg", args...)
		if err := cmd.Start(); err != nil {
			s.mu.Unlock()
			return
		}
		s.cmd = cmd
		s.starts++
		s.mu.Unlock()
		_ = cmd.Wait()
		time.Sleep(200 * time.Millisecond)
	}
}

// Pause kills ffmpeg and keeps it down until Resume.
func (s *RTMPSource) Pause() {
	s.mu.Lock()
	s.paused = true
	if s.cmd != nil && s.cmd.Process != nil {
		_ = s.cmd.Process.Kill()
	}
	s.mu.Unlock()
}

func (s *RTMPSource) Resume() {
	s.mu.Lock()
	s.paused = false
	s.mu.Unlock()
}

func (s *RTMPSource) Close() {
	select {
	case <-s.stop:
		return
	default:
	}
	close(s.stop)
	s.Pause()
	s.wg.Wait()
}

// ---------------------------------------------------------------------------
// RTSP source: one shared mediamtx with ffmpeg publishers on paths
//   h264  — H.264 + G.711 µ-law
//   h265  — H.265 (only if ffmpeg has libx265)
// ---------------------------------------------------------------------------

const mediamtxVersion = "v1.9.3"

type rtspShared struct {
	once    sync.Once
	err     error
	skip    string
	base    string // rtsp://127.0.0.1:port
	procs   []*exec.Cmd
	stopped chan struct{}
	h265    bool
}

var rtsp rtspShared

// rtspSource returns the RTSP URL of a shared mediamtx path ("h264" or
// "h265"), starting mediamtx and the publishers on first use.
func rtspSource(t testing.TB, path string) string {
	t.Helper()
	requireTool(t, "ffmpeg")
	rtsp.once.Do(func() { rtsp.start(t) })
	if rtsp.skip != "" {
		t.Skip(rtsp.skip)
	}
	if rtsp.err != nil {
		t.Fatal(rtsp.err)
	}
	if path == "h265" && !rtsp.h265 {
		t.Skip("ffmpeg has no libx265")
	}
	return rtsp.base + "/" + path
}

func mediamtxBinary() (string, string) {
	if p := os.Getenv("PARITY_MEDIAMTX"); p != "" {
		return p, ""
	}
	if p, err := exec.LookPath("mediamtx"); err == nil {
		return p, ""
	}
	arch := map[string]string{"amd64": "amd64", "arm64": "arm64"}[runtime.GOARCH]
	if runtime.GOOS == "linux" && runtime.GOARCH == "arm64" {
		arch = "arm64v8"
	}
	if arch == "" {
		return "", "no mediamtx build for " + runtime.GOOS + "/" + runtime.GOARCH
	}
	cache := filepath.Join(os.TempDir(), "rtsptoweb-parity-cache", "mediamtx-"+mediamtxVersion)
	bin := filepath.Join(cache, "mediamtx")
	if _, err := os.Stat(bin); err == nil {
		return bin, ""
	}
	url := fmt.Sprintf("https://github.com/bluenviron/mediamtx/releases/download/%s/mediamtx_%s_%s_%s.tar.gz",
		mediamtxVersion, mediamtxVersion, runtime.GOOS, arch)
	c := &http.Client{Timeout: 2 * time.Minute}
	res, err := c.Get(url)
	if err != nil {
		return "", "mediamtx download failed: " + err.Error()
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", fmt.Sprintf("mediamtx download %s: HTTP %d", url, res.StatusCode)
	}
	gz, err := gzip.NewReader(res.Body)
	if err != nil {
		return "", "mediamtx archive: " + err.Error()
	}
	tr := tar.NewReader(gz)
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return "", err.Error()
	}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", "mediamtx archive: " + err.Error()
		}
		if h.Name != "mediamtx" {
			continue
		}
		tmp := bin + ".tmp"
		f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return "", err.Error()
		}
		if _, err := io.Copy(f, io.LimitReader(tr, 200<<20)); err != nil {
			f.Close()
			return "", err.Error()
		}
		f.Close()
		if err := os.Rename(tmp, bin); err != nil {
			return "", err.Error()
		}
		return bin, ""
	}
	return "", "mediamtx binary not in archive"
}

func (r *rtspShared) start(t testing.TB) {
	bin, skip := mediamtxBinary()
	if skip != "" {
		r.skip = skip
		return
	}
	dir, err := os.MkdirTemp(tmpRoot, "mediamtx-")
	if err != nil {
		r.err = err
		return
	}
	port := freePort(t)
	cfg := fmt.Sprintf(`logLevel: warn
api: no
metrics: no
pprof: no
playback: no
rtsp: yes
protocols: [tcp]
rtspAddress: 127.0.0.1:%d
rtmp: no
hls: no
webrtc: no
srt: no
paths:
  all_others:
`, port)
	cfgPath := filepath.Join(dir, "mediamtx.yml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o644); err != nil {
		r.err = err
		return
	}
	logs := &syncBuffer{}
	m := exec.Command(bin, cfgPath)
	m.Dir = dir
	m.Stdout, m.Stderr = logs, logs
	if err := m.Start(); err != nil {
		r.skip = "mediamtx does not start: " + err.Error()
		return
	}
	r.procs = append(r.procs, m)
	r.stopped = make(chan struct{})
	r.base = fmt.Sprintf("rtsp://127.0.0.1:%d", port)
	if !eventually(10*time.Second, func() bool {
		c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if err == nil {
			c.Close()
			return true
		}
		return false
	}) {
		r.err = fmt.Errorf("mediamtx not listening: %s", logs.String())
		return
	}
	enc, _ := exec.Command("ffmpeg", "-hide_banner", "-encoders").Output()
	r.h265 = strings.Contains(string(enc), "libx265")

	publish := func(path string, video []string, audio bool) {
		args := []string{"-hide_banner", "-loglevel", "error", "-nostdin"}
		args = append(args, lavfiVideo()...)
		if audio {
			args = append(args, "-f", "lavfi", "-i", "sine=frequency=1000:sample_rate=8000")
		}
		args = append(args, video...)
		if audio {
			args = append(args, "-c:a", "pcm_mulaw", "-ar", "8000", "-ac", "1")
		}
		args = append(args, "-f", "rtsp", "-rtsp_transport", "tcp", r.base+"/"+path)
		go func() {
			for {
				select {
				case <-r.stopped:
					return
				default:
				}
				cmd := exec.Command("ffmpeg", args...)
				if cmd.Start() != nil {
					return
				}
				portMu.Lock()
				r.procs = append(r.procs, cmd)
				portMu.Unlock()
				_ = cmd.Wait()
				time.Sleep(300 * time.Millisecond)
			}
		}()
	}
	publish("h264", x264Args(), true)
	if r.h265 {
		publish("h265", x265Args(), false)
	}
	// give the publishers time to announce
	if !waitRTSP(r.base+"/h264", 15*time.Second) {
		r.err = fmt.Errorf("h264 publisher not ready; mediamtx logs:\n%s", logs.String())
	}
	if r.h265 && !waitRTSP(r.base+"/h265", 15*time.Second) {
		r.h265 = false
	}
}

// waitRTSP probes an RTSP URL with ffprobe until it answers.
func waitRTSP(url string, d time.Duration) bool {
	return eventually(d, func() bool {
		cmd := exec.Command("ffprobe", "-v", "error", "-rtsp_transport", "tcp", "-show_entries", "stream=codec_name", "-of", "csv=p=0", url)
		out, err := cmd.Output()
		return err == nil && len(strings.TrimSpace(string(out))) > 0
	})
}

func stopSharedSources() {
	if rtsp.stopped != nil {
		close(rtsp.stopped)
	}
	portMu.Lock()
	procs := rtsp.procs
	portMu.Unlock()
	for _, p := range procs {
		if p.Process != nil {
			_ = p.Process.Kill()
		}
	}
}
