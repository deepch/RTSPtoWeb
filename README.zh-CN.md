[English](README.md) · **简体中文** · [Español](README.es.md) · [Русский](README.ru.md) · [Português (Brasil)](README.pt-BR.md) · [日本語](README.ja.md) · [Deutsch](README.de.md) · [Français](README.fr.md)

# RTSPtoWeb

[![Go 1.26.10](https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go&logoColor=white)](go.mod) [![GitHub release](https://img.shields.io/github/v/release/deepch/RTSPtoWeb)](https://github.com/deepch/RTSPtoWeb/releases)

在浏览器中查看网络摄像机。一个 Go 可执行文件内置网页界面，通过 WebRTC、MSE、HLS 或 LL-HLS 分发摄像机的原始音视频。

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="六路实时画面" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="手机上的 WebRTC 播放器" width="22%">
</p>

> 源代码和截图 · [master @ 45b03f8](https://github.com/deepch/RTSPtoWeb/tree/45b03f85154e9d9e2d1efced25b54a05995c3112) · [发布版源码 v3.1.2](https://github.com/deepch/RTSPtoWeb/releases/tag/v3.1.2)

- **Live** — 先选中画面，再从列表中选择其他摄像机。其余画面继续播放。也可以单独切换该画面的通道或协议。
- **Multiview** — 拖动和缩放画面，在当前浏览器中保存命名视图，或全屏查看单台摄像机。

| [使用指南](doc/guide.md) | [架构](doc/architecture.md) | [接口](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## 快速开始

[播放器](docs/recovery.md)会自动重连。可在 Automatic quality 中为每台摄像机启用主辅码流切换。

需要 Go 1.26.10 或更高版本。在当前检出的目录中使用新的本地文件启动。示例无需摄像机即可运行。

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

[本地测试流](doc/guide.md#first-run-without-a-camera) · `rtsp://127.0.0.1:19554/demo`

<http://127.0.0.1:8083/> — 打开 **Add camera**，输入 RTSP 地址并保存。建议先用 H.264。此示例没有身份验证，仅限本机回环地址。

在本地构建 Docker 镜像。Linux 主机网络模式会保留示例中的回环地址绑定。挂载可写的配置目录以保存更改。

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

### [Docker Compose](compose.yaml)

请先停止之前的服务器。Compose 在 127.0.0.1:8083 上发布 HTTP 服务，使用独立的命名卷。使用 WebRTC 时还应检查 ICE 连通性。

```bash
docker compose up --build -d
```

<http://127.0.0.1:8083/> · `docker compose down`

## 工作原理

[仪表板](docs/dashboard.md)显示摄像机统计信息，不会启动空闲视频源。

每个活动通道只建立一个上游连接，供多个观众共享。启用 `on_demand` 后，首位观众触发连接，否则服务器持续连接。

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## 配置

[PTZ 控制](docs/ptz.md)需要管理员凭据和 ONVIF 摄像机。

将示例地址替换为摄像机地址。空 ICE 列表会禁用外部 STUN 和 TURN。远程访问需配置身份验证、HTTPS 和可达的 ICE 候选地址。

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

## 接口

[WHEP 播放](docs/whep.md)使用 SDP 和会话 URL。

列出摄像机并嵌入 MSE 播放器。示例使用流 ID `gate` 和通道 `0`。

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## 界面预览

![重点画面布局](doc/img/desktop-focus.jpg)

*重点画面布局 · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="单路播放" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="手机多画面" width="22%">
</p>

| 摄像机列表 | 服务器设置 |
|---|---|
| ![摄像机列表](doc/img/desktop-cameras.jpg) | ![服务器设置](doc/img/desktop-settings.jpg) |

## 限制

不转码，也不提供 RTSP 输出。播放取决于浏览器支持的编解码器。HLS 比 WebRTC 缓冲更多视频。缩短关键帧间隔可加快启动。

[故障排除](doc/guide.md#troubleshooting) · 播放卡顿时，请检查源编码、关键帧和 ICE 候选地址。

## 开发

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

[RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [vdk](https://github.com/deepch/vdk) · [onvif](https://github.com/deepch/onvif)

## 许可证

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
