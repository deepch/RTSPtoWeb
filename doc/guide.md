# RTSPtoWeb guide

[Overview](../README.md) · [Architecture](architecture.md) · [API](api.md) · [Server Settings](server-settings.md)

## Install

This guide follows master after [the dashboard and server update](https://github.com/deepch/RTSPtoWeb/pull/648). Released images may differ.

```bash
git clone https://github.com/deepch/RTSPtoWeb
cd RTSPtoWeb
git fetch origin master
git switch --detach FETCH_HEAD
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
./rtsptoweb -help
```

Use Go 1.26.10 or newer. The module suggests 1.27.5. The binary includes the web assets. Follow the [quick start](../README.md#quick-start) to create a private configuration outside the checkout. The shipped container configuration starts with no cameras and listens on :8083. Pass your own file explicitly.

```bash
./rtsptoweb -config ../camera-config/config.json
```

To start a container without a host configuration file, initialize a new path in a named volume. The built-in /config/config.json already exists. Use a distinct name.

```bash
CONFIG_STRING='{"server":{"http_port":":8083","http_demo":true,"ice_servers":[]},"streams":{}}' \
docker run --rm -p 127.0.0.1:8083:8083 -v cameras:/config -e CONFIG_STRING \
  rtsptoweb:local --config /config/site.json --init-config-env CONFIG_STRING
```

The first start validates the JSON and creates a private file. The volume must support hard links. Existing files always take precedence, so restarting preserves dashboard edits. Add `--check` to validate without writing. Environment variables can be visible in container metadata. Use a protected file for credentials.

## Command line

Run `make build` for a versioned binary in bin/. Plain go builds report dev. Use `--help`, `--version` or `--check -c FILE` without starting listeners. The check validates JSON and configuration constraints without contacting sources. It does not test camera reachability, certificates or write permissions. Invalid arguments and invalid configuration return a nonzero exit code. The default path is config.json in the current directory. UI and API changes are written back to that file.

```bash
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
make run CONFIG=../camera-config/config.json
```

The old `-config FILE` and `-debug=false` spellings still work. Build scripts that used the module root must target `./cmd/rtsptoweb`. Use `make vet`, `make test` and `make parity` for verification.

## First run without a camera

Start with the empty configuration. Visit <http://127.0.0.1:8083/>. If you have FFmpeg with libx264 and MediaMTX, create a local moving source. These tools are only for generating test footage. Save this as media.yml in a temporary directory.

```yaml
rtspAddress: 127.0.0.1:19554
protocols: [tcp]
rtmp: false
hls: false
webrtc: false
srt: false
paths:
  demo:
```

Run each process in a separate terminal. This recipe targets MediaMTX 1.9.3.

```bash
mediamtx media.yml
```

```bash
ffmpeg -re -f lavfi -i testsrc2=size=960x540:rate=20 -an \
  -c:v libx264 -preset ultrafast -tune zerolatency -g 20 \
  -f rtsp -rtsp_transport tcp rtsp://127.0.0.1:19554/demo
```

Add that RTSP URL in **Add camera**, or use the [API example](api.md#first-stream) to assign ID `gate`. Stop the publisher after testing.

## Sources

Each stream is a named camera with a map of string channel IDs. Use channel `0` for the main picture and another for a lower bitrate. The server forwards compressed tracks. It does not create a lower resolution.

| Source | Setup |
|---|---|
| RTSP, RTSPS | Use the camera's media path. TCP is the default. Try `udp` on a controlled LAN. Keep certificate verification enabled. |
| RTMP, RTMPS | Supply an existing URL such as `rtmp://host/app/stream`. The server reads it as a client. It does not accept incoming publishes. |
| SRT, DVRIP | Configure the source URL in the file. See [dialer selection](../internal/source/dial.go). |
| ONVIF | Open [Discover cameras](#discover-cameras) or enter the device address manually. Choose the main profile and an optional sub profile before saving. |
| Outbound RTMP | With [#639](https://github.com/deepch/RTSPtoWeb/pull/639), save the channel first. Open RTMP push in Edit camera and add a trusted destination. Treat its stream key as a password. |

Under Advanced, `retry_seconds` controls the reconnect delay and `packet_timeout_seconds` controls source silence. `max_viewers` caps viewers. Zero inherits defaults. Top-level `channel_defaults` fills empty names and URLs and zero numeric values. Boolean defaults such as `udp` and `on_demand` combine with the channel using logical OR. Set `audio` to true for audio. Avoid enabling `debug` on real credentials.

For a camera that expires idle sessions after 10 seconds, set **RTSP keep-alive** (`rtsp_keep_alive_seconds`) to 5. The client sends OPTIONS during packet reads. For slow session negotiation, raise **RTSP setup timeout** (`rtsp_setup_seconds`) to 45. This covers the handshake through codec discovery after the TCP connection. The initial TCP dial still has a three-second limit. Both values accept 1–120 seconds. Zero inherits the channel defaults, then the relay default of 10 seconds each. Viewer and packet timeouts are independent.

WebRTC closes video sessions after 30 seconds without supported video packets, even if audio continues. To detect missing keyframes, set `webrtc_keyframe_seconds` to 1–120 seconds, comfortably longer than the source GOP. This replaces the video timeout with a keyframe deadline. Zero inherits the channel default, otherwise keyframe monitoring stays off. Audio-only streams still use packet activity.

## Camera order

With two or more cameras, use the selector in **Cameras** to sort by ID or by name. Names use natural ordering, so Camera 2 precedes Camera 10. The browser remembers this choice for the current origin. Multiview tile positions are independent. In Live, use Edit to arrange the cameras and save a named layout for later use.

## Audio

Set `"audio":true` on the source channel. For WebRTC use G.711 μ-law (PCMU), G.711 A-law (PCMA) or Opus. The browser must negotiate both audio and video. The [example](../docs/examples/webrtc/main.js) requests one receive-only transceiver for each and combines incoming tracks into one MediaStream. It starts muted for autoplay. Use the player controls to unmute.

For MSE, HLS and LL-HLS use a camera profile with AAC. To check decoding with Chrome and Playwright, run `node test/ui/aac.cjs` against gate/0 carrying H.264 and AAC. A camera offering only AAC will not supply WebRTC audio through this relay. If available, use different camera profiles for different player types. Check the source track list at `/stream/gate/channel/0/codec` before troubleshooting browser playback.

## Viewing

Select a tile in Live, then a camera. On a phone, tap the name and search. Choose Fit for the entire picture, Cover to crop or Stretch to fill. In Edit grid, move and resize with the handles. Save a named view locally. Layouts live in browser storage, separately from camera configuration.

| Player | When to use it |
|---|---|
| MSE | Live fMP4 through a WebSocket. Allow Upgrade through the proxy. |
| WebRTC | Interactive monitoring. Signalling uses HTTP, media needs an ICE path. |
| HLS | HTTP playlists with segmented video. The first playlist normally waits for five complete segments. For long GOPs, two or more segments covering at least ten seconds also qualify. |
| LL-HLS | Parts and blocking playlist reloads. Avoid proxy buffering and caching live playlists. |

Embed a single player with `?embed=1` as in the [README](../README.md#api). Use HTTPS on both sides of a secure page. The parent must allow autoplay and fullscreen. The All page opens four players and consumes additional bandwidth.

## Docker

Run `docker compose up --build -d` and open <http://127.0.0.1:8083/>. Compose publishes HTTP to loopback and keeps configuration, recordings and the certificate cache in named volumes. Use `docker compose down` to stop without removing data. Do not mount a private configuration inside the Docker build context. Build from a clean checkout. Use a separate config directory for credentials.

Stop the native process before reusing its ports. The [Linux command](../README.md#quick-start) uses host networking. With [#635](https://github.com/deepch/RTSPtoWeb/pull/635) the container runs as UID and GID 65532. Give that identity access to a dedicated copy of the config directory and existing recording and certificate volumes. Check ownership before switching. Atomic saves need directory write permission. Mount the directory rather than an individual file.

For a bridge network set `http_port` to `:8083` inside the container. Publish only to localhost for local HTTP tests. A loopback camera inside a container refers to that container. Use a reachable camera address.

```bash
docker run --rm -p 127.0.0.1:8083:8083 \
  -v "$PWD/../camera-config:/config" \
  -v camera-recordings:/app/save -v camera-cache:/cache rtsptoweb:local
```

## Network and access

Set both `http_login` and `http_password` for management, and `http_auth: true` to cover pages too. Set `http_demo: false` for an API-only deployment. Protect media separately through `token.enable` and `token.backend` or an authenticated reverse proxy. Restrict access to trusted administrators, including the ability to configure network destinations. Keep config files and backups private.

Terminate HTTPS at your proxy or configure `https`, `https_port`, `https_cert` and `https_key`. For automatic certificates configure `https_auto_tls` and `https_auto_tls_name` and preserve the cache. Restrict plain HTTP separately. Preserve Host and WebSocket upgrade headers. Settings writes check the actual request origin and TLS state, so use matching HTTPS upstream for HTTPS administration.

For WebRTC behind NAT, choose a fixed `webrtc_port` such as 8443, publish both `-p 8443:8443/udp` and `-p 8443:8443/tcp` and set `ice_candidates` to the reachable public IP. Alternatively forward the configured UDP range. The fixed port listens on all interfaces. See [ICE behavior](server-settings.md#ice-behavior) for STUN, TURN credentials and browser limits. Restart after changing settings.

## Migration from master

1. Back up the entire configuration, recordings and certificate cache. Test a copy on different ports. Keep the old binary for rollback.
2. Keep stream IDs, channels and `-config`. Replace server `debug` and `http_debug` with `log_level`. Remove `http_dir` and `rtsp_port`. The UI is embedded and the RTSP output server is retired. Move any consumers of that output to the source or a separate relay.
3. Review `channel_defaults` explicitly. Legacy `server.defaults` had no effect. Retired keys are discarded on save. The old `-debug` flag only warns.
4. Check [API changes](api.md#compatibility), browser codecs, password masking, write permissions, ICE and any token callback. Compare the same camera in each player before moving traffic. Restore the original file with the old binary if rolling back.

## Troubleshooting

- Empty catalog: verify the path passed to `-config` and the selected server.
- Connecting: test the URL from the server network, check the camera keyframe interval, then inspect channel info and the connection log.
- MSE works but WebRTC fails: check ICE candidates and UDP/TCP reachability. A reverse proxy alone does not carry WebRTC media.
- Video without audio: check `audio`, browser mute policy and codec support. Try H.264 with a browser-compatible audio track.
- Read-only settings: configure Basic credentials, check directory permissions and origin, then restart manually after saving.

## Discover cameras

1. Configure both `http_login` and `http_password` on the server. Use HTTPS or loopback. Open **Cameras → Discover cameras** or **Add camera → Discover cameras**. The direct link is `/ui/stream/add?discover=1`. Opening it does not start a search.
2. On an authorized network, choose **Start search**. ONVIF WS-Discovery runs from the server, including its container network namespace. The search uses multicast and eligible connected IPv4 subnets for up to 20 seconds. Cancel or repeat it as needed. If VLANs, firewall rules or container isolation block discovery, enter the device service address manually.
3. Review the name, advertised hardware and service address. **Already added** means the responding IP matches a configured source or ONVIF host. Names and models come from the network and do not authenticate the device. Verify the destination before providing credentials.
4. Select a camera, enter its credentials and click **Load profiles**. Choose the main stream and optionally a distinct lower-resolution sub stream. **Use profiles** fills the form. Review each channel before selecting **Save camera**. Only this last step writes camera settings and credentials to the server configuration. Protect that file.
5. Where supported, the saved ONVIF settings enable PTZ. The two streams are separate channels. Automatic quality remains opt-in.
