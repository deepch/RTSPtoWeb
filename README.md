**English** · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Русский](README.ru.md) · [Português (Brasil)](README.pt-BR.md) · [日本語](README.ja.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

# RTSPtoWeb

[![Go 1.26.10](https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go&logoColor=white)](go.mod) [![GitHub release](https://img.shields.io/github/v/release/deepch/RTSPtoWeb)](https://github.com/deepch/RTSPtoWeb/releases)

Watch IP cameras in a browser. One Go binary serves the UI and delivers the original camera tracks over WebRTC, MSE, HLS or LL-HLS.

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="Six live cameras" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="WebRTC on a phone" width="22%">
</p>

> Source and screenshots · [master @ 45b03f8](https://github.com/deepch/RTSPtoWeb/tree/45b03f85154e9d9e2d1efced25b54a05995c3112) · [Release source v3.1.2](https://github.com/deepch/RTSPtoWeb/releases/tag/v3.1.2)

- **Live** — Select a tile, then choose another camera from the list. Other feeds keep playing. Change the channel or protocol for just that tile.
- **Multiview** — Resize and move tiles, save named views in this browser and open a single camera full screen.

| [Guide](doc/guide.md) | [Architecture](doc/architecture.md) | [API](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## Quick start

[Players](docs/recovery.md) reconnect automatically. Enable main/sub switching per camera in Automatic quality.

Use Go 1.26.10 or later. Run from this checkout with a new local file. The example starts without a camera.

```bash
(
set -e
mkdir -m 700 ../camera-config
cat > ../camera-config/config.json <<'JSON'
{"server":{"http_port":"127.0.0.1:8083","http_demo":true,"ice_servers":[]},"streams":{}}
JSON
go run ./cmd/rtsptoweb --check --config ../camera-config/config.json &&
go run ./cmd/rtsptoweb --config ../camera-config/config.json
)
```

[Local test stream](doc/guide.md#first-run-without-a-camera) · `rtsp://127.0.0.1:19554/demo`

<http://127.0.0.1:8083/> — Open **Add camera**, enter your RTSP URL and save. Start with H.264. Keep this unauthenticated example on loopback.

Build Docker locally. On Linux, host networking preserves the loopback binding in the example. Mount a writable configuration directory to save changes.

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

### [Docker Compose](compose.yaml)

Stop the previous server first. Compose publishes HTTP on 127.0.0.1:8083 and uses separate named volumes. For WebRTC, also check ICE connectivity.

```bash
docker compose up --build -d
```

<http://127.0.0.1:8083/> · `docker compose down`

## How it works

[Dashboard](docs/dashboard.md) shows camera statistics without waking idle sources.

One connection per active channel feeds multiple viewers. With `on_demand` the first viewer starts the source. Otherwise the server keeps it connected.

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## Configuration

[PTZ controls](docs/ptz.md) require management credentials and an ONVIF camera.

Replace the example address with your camera. An empty ICE list disables external STUN and TURN. For remote viewing, configure authentication, HTTPS and reachable ICE candidates.

```json
{
  "server": {
    "http_demo": true,
    "http_port": "127.0.0.1:8083",
    "ice_servers": []
  },
  "streams": {
    "gate": {
      "name": "Gate",
      "channels": {
        "0": {"url": "rtsp://127.0.0.1:19554/demo", "on_demand": true}
      }
    }
  }
}
```

[WebRTC · ICE · TURN](doc/server-settings.md) · [RTSP · RTMP · ONVIF](doc/guide.md#sources)

## API

[WHEP playback](docs/whep.md) uses raw SDP and a session URL.

List cameras and embed the MSE player. The examples assume stream ID `gate` and channel `0`.

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## Gallery

![Focus layout](doc/img/desktop-focus.jpg)

*Focus layout · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="Single player" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="Mobile grid" width="22%">
</p>

| Camera catalog | Server settings |
|---|---|
| ![Camera catalog](doc/img/desktop-cameras.jpg) | ![Server settings](doc/img/desktop-settings.jpg) |

## Limitations

No transcoding or RTSP output. Playback depends on browser codecs. HLS buffers more video than WebRTC. Shorter keyframe intervals reduce startup delay.

[Troubleshooting](doc/guide.md#troubleshooting) · If playback stalls, check the source codec, keyframes and ICE candidates.

## Development

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

[RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [vdk](https://github.com/deepch/vdk) · [onvif](https://github.com/deepch/onvif)

## License

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
