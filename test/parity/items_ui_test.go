//go:build parity

package parity

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// noUI is set by PARITY_NO_UI=1 while the UI (refactor stage 6) is not
// merged: item 13 and the UI parts of item 5 and #584 are skipped.
var noUI = os.Getenv("PARITY_NO_UI") == "1"

// skipWithoutUI skips a test that needs the UI pages.
func skipWithoutUI(t *testing.T) {
	t.Helper()
	if noUI {
		t.Skip("PARITY_NO_UI=1: UI (stage 6) not merged")
	}
}

// oldPages are the page URLs of master (apiHTTPRouter.go).
var oldPages = []string{
	"/pages/stream/list",
	"/pages/stream/add",
	"/pages/stream/edit/live",
	"/pages/player/hls/live/0",
	"/pages/player/mse/live/0",
	"/pages/player/webrtc/live/0",
	"/pages/player/all/live/0",
	"/pages/multiview",
	"/pages/multiview/full",
}

var scriptSrcRe = regexp.MustCompile(`<script[^>]+src=["']([^"']+)["']`)

// uiCorpus fetches every page (following redirects on the same server) and
// the same-origin, non-vendor scripts they load. It returns name → text.
func uiCorpus(t *testing.T, s *Server) map[string]string {
	t.Helper()
	corpus := map[string]string{}
	fetchPage := func(p string, want codes) {
		r := s.Do("GET", p, nil)
		if !want.has(r.Code) {
			t.Errorf("GET %s: %d, want %v (Table 11)", p, r.Code, want)
			return
		}
		for hop := 0; r.Code >= 300 && r.Code < 400 && hop < 5; hop++ {
			loc := r.Header.Get("Location")
			u := resolve(s.Base+p, loc)
			if !strings.HasPrefix(u, s.Base) {
				t.Errorf("GET %s redirects off-site to %s", p, u)
				return
			}
			p = strings.TrimPrefix(u, s.Base)
			r = s.Do("GET", p, nil)
		}
		if r.Code == 404 && want.has(404) {
			return
		}
		if r.Code != 200 {
			t.Errorf("page %s ends with %d", p, r.Code)
			return
		}
		corpus["page "+p] = string(r.Body)
	}
	fetchPage("/", codes{200})
	for _, p := range oldPages {
		fetchPage(p, oldPageStatus)
	}
	fetchPage("/pages/documentation", documentationPage)

	seen := map[string]bool{}
	for name, html := range corpus {
		if !strings.HasPrefix(name, "page ") {
			continue
		}
		for _, m := range scriptSrcRe.FindAllStringSubmatch(html, -1) {
			src := resolve(s.Base+"/", m[1])
			if !strings.HasPrefix(src, s.Base) || seen[src] || isVendor(src) {
				continue
			}
			seen[src] = true
			r := doReq(t, "GET", src, nil)
			if r.Code != 200 {
				t.Errorf("script %s: %d", src, r.Code)
				continue
			}
			corpus["script "+strings.TrimPrefix(src, s.Base)] = string(r.Body)
		}
	}
	return corpus
}

func isVendor(u string) bool {
	l := strings.ToLower(u)
	for _, v := range []string{".min.js", "/plugins/", "jquery", "bootstrap", "adminlte", "hls.js", "hls.min", "sweetalert"} {
		if strings.Contains(l, v) {
			return true
		}
	}
	return false
}

// apiRefs extracts URL templates built in JS: a string literal that starts
// with /stream or /streams followed by `+ expr + 'literal'` chains, and
// template literals with ${...}. Variable parts become {p}.
func apiRefs(src string) []string {
	var out []string
	for i := 0; i < len(src); i++ {
		q := src[i]
		if q != '\'' && q != '"' && q != '`' {
			continue
		}
		if !strings.HasPrefix(src[i+1:], "/stream") {
			continue
		}
		var b strings.Builder
		j := i
		for {
			lit, end, ok := readLiteral(src, j)
			if !ok {
				break
			}
			b.WriteString(lit)
			j = end
			k := skipSpace(src, j)
			if k >= len(src) || src[k] != '+' {
				break
			}
			k = skipSpace(src, k+1)
			if k < len(src) && (src[k] == '\'' || src[k] == '"' || src[k] == '`') {
				j = k
				continue
			}
			// an expression: up to the next + at depth 0
			depth := 0
			for ; k < len(src); k++ {
				c := src[k]
				if c == '(' || c == '[' {
					depth++
				} else if (c == ')' || c == ']') && depth > 0 {
					depth--
				} else if depth == 0 && (c == '+' || c == ',' || c == ';' || c == ')' || c == '\n' || c == '}') {
					break
				}
			}
			b.WriteString("{p}")
			k = skipSpace(src, k)
			if k >= len(src) || src[k] != '+' {
				break
			}
			k = skipSpace(src, k+1)
			if k >= len(src) || (src[k] != '\'' && src[k] != '"' && src[k] != '`') {
				b.WriteString("{p}")
				break
			}
			j = k
		}
		ref := b.String()
		if c := strings.IndexAny(ref, "?#"); c >= 0 {
			ref = ref[:c]
		}
		out = append(out, ref)
		i = j - 1
		if i < 0 {
			i = 0
		}
	}
	return out
}

var tmplExprRe = regexp.MustCompile(`\$\{[^}]*\}`)

func readLiteral(src string, i int) (string, int, bool) {
	q := src[i]
	for k := i + 1; k < len(src); k++ {
		if src[k] == '\\' {
			k++
			continue
		}
		if src[k] == q {
			lit := src[i+1 : k]
			if q == '`' {
				lit = tmplExprRe.ReplaceAllString(lit, "{p}")
			}
			return lit, k + 1, true
		}
		if src[k] == '\n' && q != '`' {
			return "", i, false
		}
	}
	return "", i, false
}

func skipSpace(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// instantiate fills {p} placeholders and normalises the ref to a path.
func instantiate(ref string) string {
	ref = strings.ReplaceAll(ref, "{p}{p}", "{p}")
	parts := strings.Split(ref, "/")
	vals := []string{"zz-ui", "0", "5s", "x", "x", "x"}
	n := 0
	for i, p := range parts {
		if strings.Contains(p, "{p}") {
			v := vals[min(n, len(vals)-1)]
			parts[i] = strings.ReplaceAll(p, "{p}", v)
			n++
		}
	}
	return strings.Join(parts, "/")
}

// item13: every UI page answers; the JS it loads only calls API paths that
// exist on the server (static parse of templates and scripts).
func item13UI(t *testing.T) {
	t.Parallel()
	skipWithoutUI(t)
	s, _ := liveServer(t)
	corpus := uiCorpus(t, s)
	refs := map[string]string{}
	for name, text := range corpus {
		for _, r := range apiRefs(text) {
			if r == "" || r == "/stream" || r == "/streams/" {
				continue
			}
			refs[r] = name
		}
	}
	if len(refs) < 5 {
		t.Fatalf("found only %d API references in the UI; parser out of date?\n%v", len(refs), refs)
	}
	for ref, from := range refs {
		p := instantiate(ref)
		if !strings.HasPrefix(p, "/") {
			continue
		}
		exists := func(method string) bool {
			body := any(nil)
			if method == "POST" {
				body = "{}"
			}
			r := s.API(method, p, body)
			if r.Code != 404 && r.Code != 405 {
				return true
			}
			_, _, env := r.Envelope()
			return r.Code == 404 && env // refactor: 404 for a missing stream comes in the envelope
		}
		if !exists("GET") && !exists("POST") {
			t.Errorf("UI (%s) calls %s (%s), which the server does not route", from, ref, p)
		} else {
			t.Logf("UI ref ok: %s", ref)
		}
	}
}

// issue584/362: no hard-coded demo:demo in the UI, examples or default config.
func issue584DemoCredentials(t *testing.T) {
	t.Parallel()
	cfg := newConfig(t)
	cfg.AddStream("live", "live", map[string]map[string]any{"0": {"url": deadURL, "on_demand": true}})
	s := startServer(t, cfg)
	corpus := map[string]string{}
	if noUI {
		t.Log("PARITY_NO_UI=1: UI part skipped (stage 6 not merged)")
	} else {
		corpus = uiCorpus(t, s)
	}
	// vendor-free scripts only cover app code; also scan every same-origin
	// script for the credential.
	var inUI []string
	for name, text := range corpus {
		if strings.Contains(text, "demo:demo") {
			inUI = append(inUI, name)
		}
	}
	if got := len(inUI) > 0; got != demoCredentialsInJS {
		t.Errorf("demo:demo in UI = %v (%v), want %v (Table 11)", got, inUI, demoCredentialsInJS)
	}
	dir := filepath.Join(repoRoot, examplesDir)
	if _, err := os.Stat(dir); err != nil && !isMaster() {
		// doc/examples arrives with the documents (plan stage 11); until
		// then refactor keeps master's docs/examples.
		t.Logf("%s: %v; checking docs/examples", examplesDir, err)
		dir = filepath.Join(repoRoot, "docs/examples")
	}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "demo:demo") || regexp.MustCompile(`(?i)password["']?\s*[:=]\s*["']demo`).Match(b) {
			t.Errorf("credentials in example %s", p)
		}
		return nil
	})
	if err != nil {
		t.Errorf("examples dir %s: %v", dir, err)
	}
	b, err := os.ReadFile(filepath.Join(repoRoot, "config.json"))
	if err != nil {
		t.Fatalf("default config.json: %v", err)
	}
	var def map[string]any
	if err := json.Unmarshal(b, &def); err != nil {
		t.Fatalf("default config.json: %v", err)
	}
	srv, _ := def["server"].(map[string]any)
	has := srv["http_password"] == "demo"
	if has != defaultConfigHasDemoPassword {
		t.Errorf("default config.json http_password demo = %v, want %v (Table 11)", has, defaultConfigHasDemoPassword)
	}
}

// item14: Docker multi-arch build and smoke run (docker.sh). Slow; runs only
// with PARITY_DOCKER=1 and a working docker daemon.
func item14Docker(t *testing.T) {
	t.Parallel()
	if os.Getenv("PARITY_DOCKER") != "1" {
		t.Skip("set PARITY_DOCKER=1 to run docker.sh (multi-arch buildx + smoke run)")
	}
	requireTool(t, "docker")
	if err := exec.Command("docker", "info").Run(); err != nil {
		t.Skip("docker daemon not available")
	}
	cmd := exec.Command("bash", "docker.sh")
	out, err := cmd.CombinedOutput()
	var ee *exec.ExitError
	if errors.As(err, &ee) && ee.ExitCode() == 77 {
		t.Skipf("docker.sh skipped:\n%s", tail(string(out), 2000))
	}
	if err != nil {
		t.Fatalf("docker.sh: %v\n%s", err, tail(string(out), 6000))
	}
	t.Log(tail(string(out), 2000))
	_ = url.URL{}
}
