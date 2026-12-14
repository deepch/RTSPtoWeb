//go:build parity

package parity

// This file is the single place where PARITY_MODE=master and
// PARITY_MODE=refactor expectations differ. Every row names the plan section
// that allows the difference (rtsptoweb-refactor-plan.md, 1.4 / 1.4.1 / 1.5 /
// 0.1 / owner decisions in section 4) so it can be checked against the plan
// line by line. Anything not listed here must behave the same in both modes.

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Mode is the behaviour the binary under test is expected to have.
type Mode string

const (
	ModeMaster   Mode = "master"
	ModeRefactor Mode = "refactor"
)

func currentMode() Mode {
	switch m := Mode(os.Getenv("PARITY_MODE")); m {
	case ModeMaster, ModeRefactor:
		return m
	case "":
		return ModeRefactor
	default:
		panic("PARITY_MODE must be master or refactor, got " + string(m))
	}
}

var mode = currentMode()

func isMaster() bool { return mode == ModeMaster }

// pick returns the master or refactor value for the current mode.
func pick[T any](master, refactor T) T {
	if isMaster() {
		return master
	}
	return refactor
}

// codes is a set of acceptable HTTP status codes.
type codes []int

func (c codes) has(v int) bool {
	for _, x := range c {
		if x == v {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// Table 1. HTTP status codes of the management and video API (plan 1.4:
// "HTTP codes: 404, 400, 401/403, 503 while there are no codecs (#423)").
// Body stays in the {status, payload} envelope in both modes.
// ---------------------------------------------------------------------------

type codeCase struct {
	Name     string
	Master   codes
	Refactor codes
	Plan     string
}

var codeTable = map[string]codeCase{
	"missing_stream": {"stream or channel does not exist (info, edit, delete, reload, codec, channel ops)",
		codes{500}, codes{404}, "1.4 codes"},
	"already_exists": {"add of an existing stream or channel",
		codes{500}, codes{409}, "1.4.1 codes (Architect): 409 Conflict, envelope status 0"},
	"bad_json": {"malformed JSON body",
		codes{400}, codes{400}, "parity"},
	"codec_not_ready": {"GET .../codec while the source has no codecs (#423)",
		codes{500}, codes{503}, "1.4 #423"},
	"video_missing_stream": {"HLS/HLS-LL/WebRTC on a stream that does not exist",
		codes{500}, codes{404}, "1.4 codes"},
	"save_missing_stream": {"save/mp4 on a stream that does not exist (master: 200 empty body)",
		codes{200}, codes{404}, "1.4 codes"},
	"delete_post_or_delete": {"POST and DELETE on .../delete (master has GET only: gin 404)",
		codes{404}, codes{200}, "1.4 \"GET .../delete stays, POST and DELETE are added\""},
	"post_without_json_ctype": {"POST on a management path without Content-Type: application/json (master has no POST delete: gin 404)",
		codes{404}, codes{415}, "1.4.1 API protection (PR 627): 415, CSRF"},
	"hls_no_segments": {"HLS playlist when no segments appear within 40 s (master: 200 empty)",
		codes{200}, codes{503}, "1.4.1 HLS wait, otherwise 503"},
}

func expectCodes(key string) codes {
	c, ok := codeTable[key]
	if !ok {
		panic("unknown code case " + key)
	}
	return pick(c.Master, c.Refactor)
}

// badJSONContentType: on a malformed body gin's BindJSON already wrote
// text/plain before the JSON envelope, so master sends the envelope as
// text/plain. Refactor sends application/json (1.4.1, Architect).
var badJSONContentType = pick("text/plain", "application/json")

// refactorErrorsAreJSON: in refactor every API error (400, 401/403, 404, 409,
// 503, including video paths and token denials) is the {"status":0,
// "payload":"..."} envelope with Content-Type application/json (1.4.1,
// Architect). Master sends empty bodies on several of them (token denial,
// save on a missing stream, HLS without segments), so this is checked in
// refactor mode only; master rows keep their own checks.
var refactorErrorsAreJSON = !isMaster()

// checkErrorEnvelope applies refactorErrorsAreJSON to one error response.
func checkErrorEnvelope(t *testing.T, what string, code int, ct string, body []byte) {
	t.Helper()
	if !refactorErrorsAreJSON {
		return
	}
	if !strings.HasPrefix(ct, "application/json") {
		t.Errorf("%s: error Content-Type %q, want application/json (1.4.1)", what, ct)
	}
	if st, p, ok := (Resp{Body: body}).Envelope(); !ok || st != 0 {
		t.Errorf("%s: error %d body is not {status:0,payload}: %s", what, code, body)
	} else if s, _ := p.(string); s == "" {
		t.Errorf("%s: error payload is not a message: %s", what, body)
	}
}

// ---------------------------------------------------------------------------
// Table 2. Token backend (plan 1.4.1 first bullet).
// ---------------------------------------------------------------------------

// tokenPath describes one video path and whether master consults the token
// backend for it.
type tokenPath struct {
	Name         string
	Proto        string // proto sent to the backend
	MasterChecks bool   // master consults the backend on this path
}

var tokenPaths = []tokenPath{
	{"hls_playlist", "HLS", true},
	{"hls_segment", "HLS", false},    // master hole: TS segments not checked
	{"hlsll_playlist", "HLS", false}, // master hole
	{"hlsll_init", "HLS", true},
	{"hlsll_segment", "HLS", false}, // master hole
	{"hlsll_part", "HLS", false},    // master hole
	{"mse", "WS", true},
	{"webrtc", "WebRTC", true},
	{"save", "save", true},
}

// tokenChecked reports whether the backend must be consulted on this path.
func tokenChecked(p tokenPath) bool { return pick(p.MasterChecks, true) }

// tokenDenyHTTP is the expected HTTP status for a denied token.
// Master answers 200 with an empty body; refactor 401/403 with the envelope.
var tokenDenyHTTP = pick(codes{200}, codes{401, 403})

// tokenDenyMSEClose: master drops the TCP connection without a close frame
// (closeCode 0 here); refactor closes with 1008 policy violation.
var tokenDenyMSEClose = pick(0, 1008)

// ---------------------------------------------------------------------------
// Table 3. JSON encoding (plan 1.4 / 1.5: no HTML escaping, #367 #473).
// ---------------------------------------------------------------------------

// jsonHTMLEscaped: raw API responses and saved config.json contain &
// for '&' in master, and plain '&' in refactor.
var jsonHTMLEscaped = pick(true, false)

// ---------------------------------------------------------------------------
// Table 4. Camera password masking in API answers (owner decision 6).
// ---------------------------------------------------------------------------

var passwordMasked = pick(false, true)

// ---------------------------------------------------------------------------
// Table 5. New fields in .../info (plan 1.4: viewers, bitrate, last_error).
// ---------------------------------------------------------------------------

var infoNewFields = pick([]string(nil), []string{"viewers", "bitrate", "last_error"})

// ---------------------------------------------------------------------------
// Table 6. Config keys (plan 1.5 and 1.4.1).
// ---------------------------------------------------------------------------

// deadServerKeys are server keys master keeps writing back on save and the
// refactor drops (with a warning on load).
var deadServerKeys = []string{"rtsp_port", "http_dir", "http_debug", "debug"}

// deadKeysSaved: master writes the dead keys back; refactor drops them.
var deadKeysSaved = pick(true, false)

// legacyKeyWarning: refactor logs a warning for every old key (plus the dead
// server.defaults); master stays silent.
var legacyKeyWarning = pick(false, true)

// positionalArgsRejected: master's flag parsing silently stops at the first
// positional argument ("-debug false" drops later flags) and starts anyway;
// refactor exits with an error (1.4.1, Architect).
var positionalArgsRejected = pick(false, true)

// debugFlagWarns: -debug is accepted in both modes (the process starts and
// exits normally). Master takes it silently; refactor ignores it and logs a
// warning (plan 1.4.1, Manager decision, PR 622).
var debugFlagWarns = pick(false, true)

// ---------------------------------------------------------------------------
// Table 7. HLS (owner decision 2, plan 1.4.1, #415).
// ---------------------------------------------------------------------------

// hlsSegmentFormat is the ffprobe format_name of a /hls/ segment.
// Master: MPEG-TS. Refactor: fMP4 from vdk format/hls (decision 2).
var hlsSegmentFormat = pick("mpegts", "mov,mp4,m4a,3gp,3g2,mj2")

// hlsLazySession: refactor creates the HLS session on the first request
// (#415), master packages HLS all the time for running channels.
var hlsLazySession = pick(false, true)

// hlsIdleClose is how long after the last request the refactor session is
// closed (RTSPtoHLS default IdleTimeout 30 s). Only meaningful when
// hlsLazySession is true.
var hlsIdleClose = 30 * time.Second

// hlsllBlockingReload: a blocking playlist reload (_HLS_msn/_HLS_part)
// returns once the requested part exists (plan 1.4.1). Measured on master
// ce4559e: a request for the next part of the current segment works, a request
// for part 0 of the next segment returns after ~3.7 s WITHOUT that part (the
// 3 s wait in WaitIndex gives up and master answers 200 with an empty body).
// The inventory's "the blocking request does not actually block" is this case.
var hlsllBlockingReload = map[string]bool{
	"next_part":    true,
	"next_segment": pick(false, true),
}

// ---------------------------------------------------------------------------
// Table 8. Save to MP4 (plan 1.4.1 save).
// ---------------------------------------------------------------------------

// mp4NameHasColon: master names the file time.Now().String().
var mp4NameHasColon = pick(true, false)

// ---------------------------------------------------------------------------
// Table 9. RTSP restream (plan 0.1: "the outgoing RTSP server on rtsp_port is removed").
// ---------------------------------------------------------------------------

var rtspRestream = pick(true, false)

// ---------------------------------------------------------------------------
// Table 10. WebRTC first frame (#565: from the GOP cache without waiting for
// the next key frame). Source GOP is sourceGOP.
// ---------------------------------------------------------------------------

var webrtcFirstFrameMax = pick(sourceGOP+3*time.Second, 1500*time.Millisecond)

// ---------------------------------------------------------------------------
// Table 11. UI and examples (#584, #362, plan 1.5 and 1.6).
// ---------------------------------------------------------------------------

// demoCredentialsInJS: master index.js sends btoa("demo:demo").
var demoCredentialsInJS = pick(true, false)

// examplesDir is where the repository keeps the browser examples.
var examplesDir = pick("docs/examples", "doc/examples")

// defaultConfigHasDemoPassword: master config.json ships demo/demo.
var defaultConfigHasDemoPassword = pick(true, false)

// oldPageStatus: master serves the old page URLs, refactor redirects them
// with 301 to the new pages (plan 1.6 additions).
var oldPageStatus = pick(codes{http.StatusOK}, codes{http.StatusMovedPermanently})

// documentationPage: /pages/documentation is removed in refactor (plan 0.1).
var documentationPage = pick(codes{http.StatusOK}, codes{http.StatusMovedPermanently, http.StatusNotFound})

// skipIfMaster / skipIfRefactor are used for checks that only exist in one
// mode; the reason must point at a row above.
func skipUnless(t *testing.T, cond bool, why string) {
	t.Helper()
	if !cond {
		t.Skipf("not applicable in PARITY_MODE=%s: %s", mode, why)
	}
}
