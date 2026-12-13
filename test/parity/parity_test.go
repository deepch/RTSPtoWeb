//go:build parity

package parity

import (
	"testing"
	"time"
)

// TestParity runs the 14 items of the stage 8 acceptance checklist
// (rtsptoweb-refactor-plan.md, "Критерий паритета (этап 8)").
func TestParity(t *testing.T) {
	t.Run("item01_config", item01Config)
	t.Run("item02_config_fields", item02ConfigFields)
	t.Run("item03_api", item03API)
	t.Run("item04_cors", item04CORS)
	t.Run("item05_basic_auth", item05BasicAuth)
	t.Run("item06_token", item06Token)
	t.Run("item07_mse", item07MSE)
	t.Run("item08_webrtc", item08WebRTC)
	t.Run("item09_hls", item09HLS)
	t.Run("item10_rtsp_restream", item10RTSPRestream)
	t.Run("item11_streams_lifecycle", item11Lifecycle)
	t.Run("item12_save_mp4", item12SaveMP4)
	t.Run("item13_ui", item13UI)
	t.Run("item14_docker", item14Docker)
}

// TestIssues holds the mandatory issue tests from the plan
// ("Обязательные тесты по issues").
func TestIssues(t *testing.T) {
	t.Run("issue473_367_url_query_roundtrip", issue473URLQuery)
	t.Run("issue398_config_written_to_flag_path", issue398ConfigPath)
	t.Run("issue584_362_no_demo_credentials", issue584DemoCredentials)
	t.Run("issue415_hls_session_lazy_and_idle", issue415HLSLazy)
	t.Run("issue565_webrtc_first_frame_fast", issue565WebRTCFirstFrame)
	t.Run("issue423_codec_503_until_ready", issue423Codec)
}

// liveServer starts a server with stream "live" channel "0" fed by its own
// ffmpeg RTMP source (H.264, GOP 1 s, always on), and waits for codecs.
func liveServer(t *testing.T, edit ...func(Config)) (*Server, *RTMPSource) {
	t.Helper()
	src := startRTMPSource(t)
	cfg := newConfig(t)
	cfg.AddStream("live", "live", map[string]map[string]any{
		"0": {"name": "ch0", "url": src.URL, "on_demand": false},
	})
	for _, e := range edit {
		e(cfg)
	}
	s := startServer(t, cfg)
	waitCodecs(t, s, "live", "0")
	return s, src
}

// waitCodecs waits until .../codec answers 200 with status 1.
func waitCodecs(t *testing.T, s *Server, id, ch string) {
	t.Helper()
	if !eventually(30*time.Second, func() bool {
		r := doReqNoFatal(s.Base+"/stream/"+id+"/channel/"+ch+"/codec", s.auth...)
		st, _, ok := r.Envelope()
		return r.Code == 200 && ok && st == 1
	}) {
		t.Fatalf("stream %s/%s has no codecs after 30 s", id, ch)
	}
}

// rtspServer is liveServer with the shared mediamtx path as source.
func rtspServer(t *testing.T, path string, edit ...func(Config)) *Server {
	t.Helper()
	u := rtspSource(t, path)
	cfg := newConfig(t)
	cfg.AddStream("cam", "cam", map[string]map[string]any{
		"0": {"name": path, "url": u, "on_demand": false, "audio": true},
	})
	for _, e := range edit {
		e(cfg)
	}
	s := startServer(t, cfg)
	waitCodecs(t, s, "cam", "0")
	return s
}
