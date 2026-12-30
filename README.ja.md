[English](README.md) · [简体中文](README.zh-CN.md) · [Español](README.es.md) · [Русский](README.ru.md) · [Português (Brasil)](README.pt-BR.md) · **日本語** · [Deutsch](README.de.md) · [Français](README.fr.md)

# RTSPtoWeb

[![Go 1.26.10](https://img.shields.io/badge/Go-1.26.10-00ADD8?logo=go&logoColor=white)](go.mod) [![GitHub release](https://img.shields.io/github/v/release/deepch/RTSPtoWeb)](https://github.com/deepch/RTSPtoWeb/releases)

ブラウザーで IP カメラの映像を確認できます。単一の Go バイナリに UI を内蔵し、元の映像と音声を WebRTC、MSE、HLS、LL-HLS で配信します。

<p align="center">
  <img src="doc/img/desktop-live.jpg" alt="6 台のライブ映像" width="74%">
  &nbsp;
  <img src="doc/img/mobile-player.jpg" alt="スマートフォンの WebRTC 再生" width="22%">
</p>

> ソースコードと画面例 · [master @ 45b03f8](https://github.com/deepch/RTSPtoWeb/tree/45b03f85154e9d9e2d1efced25b54a05995c3112) · [リリースのソース v3.1.2](https://github.com/deepch/RTSPtoWeb/releases/tag/v3.1.2)

- **Live** — タイルを選んで一覧から別のカメラを指定します。他の映像は再生を続けます。チャンネルとプロトコルもタイルごとに切り替えられます。
- **Multiview** — タイルの位置やサイズを調整し、このブラウザーに名前を付けてレイアウトを保存できます。カメラ単位の全画面表示も可能です。

| [ガイド](doc/guide.md) | [アーキテクチャ](doc/architecture.md) | [API](doc/api.md) |
|---|---|---|
| Docker · ICE · [master](doc/guide.md#migration-from-master) | RTSP → Go → Web | HTTP · WebSocket |

## クイックスタート

[プレーヤー](docs/recovery.md)は自動で再接続します。Automatic quality でカメラごとにストリームの切り替えを有効にできます。

Go 1.26.10 以上が必要です。このバージョンのディレクトリで新しいローカルファイルを使って実行します。カメラがなくても起動できます。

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

[ローカルテスト配信](doc/guide.md#first-run-without-a-camera) · `rtsp://127.0.0.1:19554/demo`

<http://127.0.0.1:8083/> — **Add camera** を開き、RTSP URL を入力して保存します。まず H.264 をお試しください。この例では認証を使用しないため、ループバックに限定してください。

Docker イメージをローカルでビルドします。Linux のホストネットワークでは例のループバック設定が維持されます。変更を保存するには書き込み可能な設定ディレクトリをマウントしてください。

```bash
docker build -t rtsptoweb:local .
docker run --rm --network host --user "$(id -u):$(id -g)" \
  -v "$PWD/../camera-config:/config" rtsptoweb:local
```

### [Docker Compose](compose.yaml)

先に既存のサーバーを停止してください。Compose は HTTP を 127.0.0.1:8083 に公開し、独立した名前付きボリュームを使用します。WebRTC では ICE の接続も確認してください。

```bash
docker compose up --build -d
```

<http://127.0.0.1:8083/> · `docker compose down`

## 仕組み

[ダッシュボード](docs/dashboard.md)では待機中のカメラを起動せずに統計を表示できます。

アクティブなチャンネルごとに、複数の視聴者が 1 本の接続を共有します。`on_demand` が有効なら最初の視聴時に接続し、無効なら常時接続します。

```mermaid
flowchart LR
  A["RTSP / RTMP"] --> B["RTSPtoWeb"]
  B --> C["WebRTC / MSE"]
  B --> D["HLS / LL-HLS"]
```

## 設定

[PTZ 操作](docs/ptz.md)には管理用の認証情報と ONVIF カメラが必要です。

例のアドレスをカメラのものに置き換えてください。ICE リストを空にすると外部の STUN と TURN は無効になります。遠隔視聴には認証、HTTPS、到達可能な ICE 候補を設定します。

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

[WHEP 再生](docs/whep.md) では SDP とセッション URL を使用します。

カメラ一覧を取得し、MSE プレーヤーを埋め込みます。例ではストリーム ID に `gate`、チャンネルに `0` を使います。

```bash
curl -fsS http://127.0.0.1:8083/streams
```

```html
<iframe title="Gate" src="http://127.0.0.1:8083/ui/player/mse/gate/0?embed=1"
        width="640" height="360" allow="autoplay; fullscreen"></iframe>
```

## 画面例

![注目カメラを大きく表示](doc/img/desktop-focus.jpg)

*注目カメラを大きく表示 · Multiview*

<p align="center">
  <img src="doc/img/desktop-player.jpg" alt="単独プレーヤー" width="74%">
  &nbsp;
  <img src="doc/img/mobile-live.jpg" alt="スマートフォンのグリッド" width="22%">
</p>

| カメラ一覧 | サーバー設定 |
|---|---|
| ![カメラ一覧](doc/img/desktop-cameras.jpg) | ![サーバー設定](doc/img/desktop-settings.jpg) |

## 制限事項

トランスコードと RTSP 出力には対応していません。再生はブラウザーのコーデックに依存します。HLS は WebRTC より多くの映像をバッファーします。キーフレーム間隔を短くすると再生開始が早まります。

[トラブルシューティング](doc/guide.md#troubleshooting) · 再生が止まる場合は、配信元のコーデック、キーフレーム、ICE 候補を確認してください。

## 開発

```bash
CGO_ENABLED=0 go build -o rtsptoweb ./cmd/rtsptoweb
make check CONFIG=../camera-config/config.json
bin/rtsptoweb --version
go vet ./...
go test -race ./...
```

[RTSPtoWebRTC](https://github.com/deepch/RTSPtoWebRTC) · [vdk](https://github.com/deepch/vdk) · [onvif](https://github.com/deepch/onvif)

## ライセンス

[MIT](LICENSE.md) · [Andrey Semochkin](https://github.com/deepch) · [Dmitriy Vladykin](https://github.com/vdalex25) · [GitHub](https://github.com/deepch/RTSPtoWeb/graphs/contributors)
