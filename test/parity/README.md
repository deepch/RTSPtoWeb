# Parity tests (refactor stage 8)

Black-box tests that compare a RTSPtoWeb binary with the behaviour of master
ce4559e. They cover the 14-item acceptance checklist of the refactor plan
("Parity criterion (stage 8)") and the mandatory issue tests.

This directory is a separate Go module with the `parity` build tag, so the
main module's `go test ./...` and `go vet ./...` never see it.

## Run

```sh
cd test/parity
PARITY_MODE=master   go test -tags parity -v ./...   # expectations = master ce4559e
PARITY_MODE=refactor go test -tags parity -v ./...   # master + planned changes (default)
```

`-race` works for the test code itself (`go test -race -tags parity ...`).
A full run takes about 1–2 minutes; slow parts run in parallel.

| Variable | Meaning |
|---|---|
| `PARITY_MODE` | `master` or `refactor` (default `refactor`) |
| `PARITY_BIN` | binary under test; default: `go build` of the repository root into a temp dir |
| `PARITY_REPO` | repository root used for the build, `web/`, `config.json` and examples (default `../..`) |
| `PARITY_MEDIAMTX` | path to mediamtx; otherwise `mediamtx` in PATH, otherwise release v1.9.3 is downloaded to `$TMPDIR/rtsptoweb-parity-cache` (tests that need it are skipped if that fails) |
| `PARITY_DOCKER=1` | also run item 14 (`docker.sh`) |
| `PARITY_NO_UI=1` | skip item 13 and the UI parts of item 5 and #584 (while refactor stage 6 is not merged) |
| `PARITY_LOGS=1` | print server logs for passing tests too |

Running master mode against master itself:

```sh
git worktree add --detach /tmp/rtsp-master ce4559e
(cd /tmp/rtsp-master && go build -o /tmp/rtsp-master/rtsp-to-web .)
cd test/parity
PARITY_MODE=master PARITY_BIN=/tmp/rtsp-master/rtsp-to-web PARITY_REPO=/tmp/rtsp-master \
  go test -race -tags parity -v ./...
```

## Dependencies

- Go (the version in `go.mod`)
- `ffmpeg` with libx264 (H.265 tests also need libx265, otherwise skipped) and `ffprobe`
- mediamtx v1.9.3 (RTSP input: H.264 + G.711, H.265) — downloaded automatically
- docker with buildx, only for item 14

Sources are synthetic (`testsrc2`, 320x240, 25 fps, GOP 1 s): RTMP input is
ffmpeg itself (`-f flv -listen 1`), RTSP input is ffmpeg publishing to mediamtx.
The token backend is an `httptest` server inside the test that records
requests. Clients: gobwas/ws for MSE, pion/webrtc v4 for WebRTC, ffprobe for
TS / fMP4 / mp4.

## Where master and refactor differ

Every expected difference is a row in `expectations_test.go` (Tables 1–11)
with the plan section that allows it. Nothing else may differ. Notes found
while writing the tests against master ce4559e:

- HLS-LL blocking reload: a request for the next part of the current segment
  does block and returns it; a request for part 0 of the next segment returns
  after ~3.7 s without it (200, empty body). This is the inventory's
  "does not block" case; Table 7 holds both.
- On a malformed JSON body master sends the `{status, payload}` envelope with
  `Content-Type: text/plain` (gin's BindJSON writes the header first).
- Decisions recorded in the tables (Manager / Architect, plan 1.4.1):
  `-debug` is accepted in both modes; refactor logs a warning that it is
  ignored. Extra positional arguments make refactor exit with an error
  (master silently ignores them). "Already exists" is 409 in refactor.
  Every API error in refactor (400, 401/403, 404, 409, 503, video paths and
  token denials included) is the `{"status":0,"payload":"..."}` envelope with
  `Content-Type: application/json`. Refactor must block HLS-LL reloads both
  for the next part and for the next segment.
- A management POST without `Content-Type: application/json` is 415 in
  refactor (plan 1.4.1, PR 627), POST `.../delete` included; the tests send
  the header and check the 415 separately.
- `last_error` in `.../info` may be omitted while the channel has no error;
  item 3 checks it on a channel whose source keeps failing.
- On save a zero value inside a nested object (`token.enable: false`) may be
  omitted; the file loads to the same config.
- Until the documents (stage 11) land, refactor keeps master's
  `docs/examples`; #584 falls back to it when `doc/examples` is missing.

## What is automated

| Item | Test | Checks |
|---|---|---|
| 1 | `item01_config` | exit 1 on missing/broken config and busy port; `-config` path; `-h`; `-debug` accepted (warning in refactor); extra positional args (error in refactor); old-key warnings (refactor) |
| 2 | `item02_config_fields` | every master field loads; save via API keeps an equivalent file; dead keys (Table 6) |
| 3 | `item03_api` | every management row: method, path, body, code, envelope, Content-Type of errors; video paths on a missing stream |
| 4 | `item04_cors` | OPTIONS → 204 with CORS headers, also with Basic Auth on |
| 5 | `item05_basic_auth` | API closed, `http_auth` closes UI, `/static` open, video public |
| 6 | `item06_token` | backend request format, `status:"1"`, proto per path, all video paths, denial code |
| 7 | `item07_mse` | byte 9 + codecs, init, fragments (H.264, H.265), ping 0.5 s, close after 10 s without pong / without video |
| 8 | `item08_webrtc` | base64 SDP in `data`, H.264 media, `webrtc_port_min/max`, `ice_candidates`, bad offer 400 |
| 9 | `item09_hls` | ≥5 segments, 40 s wait, segment format; HLS-LL init/parts/segments, blocking reload |
| 10 | `item10_rtsp_restream` | master: ffprobe of the restream and token; refactor: port closed, warning, then skip |
| 11 | `item11_streams_lifecycle` | on_demand start/stop, reconnect, reload, edit replaces the stream and restarts |
| 12 | `item12_save_mp4` | save H.264/H.265, ffprobe, file name (Table 8) |
| 13 | `item13_ui` | every page answers (old URLs 301 in refactor); JS of the pages only calls routed API paths |
| 14 | `item14_docker` | `docker.sh`: buildx for 386/amd64/arm/v6/arm/v7/arm64 without push, smoke run with curl |

Issues (`TestIssues`): #473/#367 URL with `?` and `&` through API, save and
restart; #398 config written to the `-config` path; #584/#362 no `demo:demo`
in UI, examples and default config; #415 HLS session lazy and closed after
idle; #565 WebRTC first key frame time; #423 503 while there are no codecs.

## Manual checks (not automated)

- Browser matrix: Chrome, Firefox, Safari macOS, Safari iOS × WebRTC / MSE /
  HLS-LL / HLS × H.264 / H.265 — picture plays, audio plays where supported,
  no console errors, codec change mid-stream recovers.
- UI by hand: add/edit/delete stream with channels, multiview grid and full
  screen, protocol switch per cell, theme switch, phone layout.
- Real camera (stage 12): Channels/101 and 102, reconnect after unplugging,
  long run (hours) without memory growth.
- DVRIP and SRT input (no synthetic DVRIP source here).
- HTTPS with cert/key and autotls (needs a domain).
- WebRTC through TURN / over the internet (`ice_servers`, `ice_username`, `ice_credential`).
- Docker image on real arm/v6, arm/v7 hardware.
