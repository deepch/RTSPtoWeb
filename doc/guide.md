# User guide

Everything needed to run RTSPtoWeb: install, point it at a camera, use
the web UI, embed a picture, and fix common problems. How the process
is wired is in [architecture.md](architecture.md).

- [Install](#install)
- [First run without a camera](#first-run-without-a-camera)
- [Camera URLs](#camera-urls)
- [Configuration recipes](#configuration-recipes)
- [The web UI](#the-web-ui)
- [Embedding a camera](#embedding-a-camera)
- [Running in production](#running-in-production)
- [Troubleshooting](#troubleshooting)

## Install

### From source

Go 1.26.10 or newer. `go.mod` selects toolchain go1.27.4. gccgo does
not work.

Start the server the way the README and the Makefile do:

```bash
git clone https://github.com/deepch/RTSPtoWeb
cd RTSPtoWeb
GO111MODULE=on go run *.go
```

That reads `./config.json` and listens on the `http_port` in that file
(`:8083` in the file shipped with the repository). The demo pages are
files under `web/` (`http_dir`), loaded from the working directory, so
run this from the repository root.

Build the same set of files and run the binary:

```bash
GO111MODULE=on go build *.go
./RTSPtoWeb -config config.json
```

`./RTSPtoWeb --help` prints the flags. `-config` defaults to
`config.json`.

Cross-compile the usual Go way, still listing the source files:

```bash
GOOS=linux   GOARCH=arm64 CGO_ENABLED=0 go build -o RTSPtoWeb-arm64 *.go
GOOS=linux   GOARCH=arm   GOARM=7 CGO_ENABLED=0 go build -o RTSPtoWeb-armv7 *.go
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o RTSPtoWeb.exe *.go
```

The binary needs `config.json` and, when `http_demo` is true, the
directory named by `http_dir`.

### Docker

The Dockerfile on master is a two-stage build. The builder is
`golang:1.27-alpine`. It compiles with `CGO_ENABLED=0` to a binary
named `rtsp-to-web`. The runtime image is `alpine:3.25`, working
directory `/app`. It copies that binary, the `web/` directory, and
`config.json` to `/config/config.json`. The process starts as:

```text
./rtsp-to-web --config=/config/config.json
```

Build and run that image:

```bash
docker build -t rtsp-to-web .
docker run --name rtsp-to-web --network host rtsp-to-web
```

`--network host` matches the README. WebRTC on this binary uses a UDP
port range (`webrtc_port_min`, `webrtc_port_max`), which a bridge
network does not publish for you.

Mount another config at the path the Dockerfile reads. Keep `http_dir`
pointed at the `web` directory in the image:

```bash
docker run --name rtsp-to-web --network host \
  -v /PATH_TO_CONFIG/config.json:/config/config.json \
  rtsp-to-web
```

The README also runs the published image
`ghcr.io/deepch/rtsptoweb:latest` with the same name, network, and
config mount. That image follows this Dockerfile.

## First run without a camera

[mediamtx](https://github.com/bluenviron/mediamtx) plus ffmpeg make a
test camera in two commands:

```bash
./mediamtx &
ffmpeg -re -f lavfi -i testsrc2=size=1280x720:rate=25 \
  -c:v libx264 -profile:v baseline -bf 0 -g 50 -pix_fmt yuv420p \
  -f rtsp rtsp://127.0.0.1:8554/test
```

A stream has channels. Put the URL on channel `0`:

```json
{
  "server": {
    "http_port": ":8083",
    "http_demo": true,
    "http_dir": "web"
  },
  "streams": {
    "test": {
      "name": "test",
      "channels": {
        "0": { "url": "rtsp://127.0.0.1:8554/test", "audio": true }
      }
    }
  }
}
```

From the repository root:

```bash
GO111MODULE=on go run *.go
```

Open <http://127.0.0.1:8083>.

## Camera URLs

A channel URL is `rtsp://`, `rtsps://`, or `rtmp://`. Any other scheme
is an error.

A camera URL that contains `?` or `&` is stored as-is in the JSON
string. Do not strip or encode the query. A Dahua URL keeps
`?channel=1&subtype=0`.

Credentials go in the URL. Percent-encode special characters in the
password: `@` → `%40`, `:` → `%3A`, `#` → `%23`, `/` → `%2F`.

| Vendor | Main stream | Sub stream |
|---|---|---|
| Hikvision, HiLook | `rtsp://user:pass@ip:554/Streaming/Channels/101` | `.../Channels/102` |
| Dahua, Amcrest, Lorex | `rtsp://user:pass@ip:554/cam/realmonitor?channel=1&subtype=0` | `subtype=1` |
| Reolink | `rtsp://user:pass@ip:554/h264Preview_01_main` | `h264Preview_01_sub` |
| Axis | `rtsp://user:pass@ip/axis-media/media.amp` | `?resolution=640x360` |
| TP-Link Tapo | `rtsp://user:pass@ip:554/stream1` | `stream2` |
| Uniview | `rtsp://user:pass@ip:554/media/video1` | `media/video2` |
| ONVIF cameras | ask the camera: ONVIF Device Manager shows the stream URI | |

`rtsps://` is RTSP over TLS. The default port is 322. The certificate
is verified. A camera that ships a self-signed certificate needs
`"insecure_skip_verify": true` on that channel, or use `rtsp://` on a
trusted network.

`rtmp://` is pulled with `format/rtmp`. The usual port is 1935:

```text
rtmp://192.168.1.50/live/camera
```

NVR channels follow the vendor's numbering (`/Streaming/Channels/201`
is channel 2 on Hikvision). Prefer the sub stream for grids and phones:
it is smaller, starts faster, and decodes on more devices.

## Configuration recipes

Names below are the keys in the tree today. `audio` and
`insecure_skip_verify` keep those names.

Two keys are optional and belong to the relay-based server. The binary
built from this tree ignores them:

- `udp` on a channel. Default false. True asks the camera for RTP over
  UDP from the start.
- `webrtc_port` on the server. One UDP port and the same TCP port. It
  is mutually exclusive with `webrtc_port_min` and `webrtc_port_max`.

This binary does apply `webrtc_port_min` and `webrtc_port_max`.

`channel_defaults` is merged under every channel. A channel value
replaces the default.

### Server keys

```text
debug                 log the process
log_level             trace, debug, info, warning, error, fatal, or panic
http_demo             serve the files in http_dir
http_debug            gin debug logs
http_dir              directory of the demo files (web)
http_port             HTTP listen address, for example :8083
http_login            basic-auth user
http_password         basic-auth password
http_auth             demo pages under basic auth when login and password are both set
https                 listen with TLS
https_port            TLS listen address
https_cert            certificate file
https_key             private key file
https_auto_tls        Let's Encrypt via autotls
https_auto_tls_name   name passed to autotls
ice_servers           STUN and TURN URLs
ice_username          TURN username
ice_credential        TURN password
ice_candidates        addresses to advertise for WebRTC
webrtc_port_min       first UDP port for WebRTC (this binary)
webrtc_port_max       last UDP port for WebRTC (this binary)
webrtc_port           one UDP and TCP port (relay-based server only)
rtsp_port             RTSP server listen address, for example :5541
token.enable          ask token.backend before playback
token.backend         URL that returns {"status":"1"} or {"status":"0"}
```

### Channel keys

```text
name                  channel name
url                   rtsp://, rtsps://, or rtmp://
on_demand             true: dial only while someone watches
debug                 log the source dialogue
audio                 true: set up the audio track
insecure_skip_verify  rtsps: accept any certificate
udp                   RTP over UDP (relay-based server only, default false)
status                stored channel status
```

Management is closed by `http_login` and `http_password` together.
Without both, the API has no basic auth. `http_auth` true puts the
demo pages under that same basic auth, including `/pages/player/hls`,
`/pages/player/mse`, `/pages/player/webrtc`, and `/pages/player/all`.
The streams themselves stay without basic auth: HLS, HLS-LL, MSE,
WebRTC, and save/mp4. `token.enable` protects those streams separately,
through RemoteAuthorization.

### Home LAN

```json
{
  "server": {
    "http_port": ":8083",
    "http_demo": true,
    "http_dir": "web",
    "rtsp_port": ":5541"
  },
  "streams": {
    "front-door": {
      "name": "Front door",
      "channels": {
        "0": {
          "name": "sub",
          "url": "rtsp://admin:secret@192.168.1.64:554/Streaming/Channels/102",
          "audio": true
        }
      }
    },
    "garage": {
      "name": "Garage",
      "channels": {
        "0": {
          "url": "rtsp://admin:secret@192.168.1.65:554/h264Preview_01_sub",
          "on_demand": true,
          "audio": true
        }
      }
    }
  }
}
```

`front-door` stays connected and opens at once. `garage` connects only
while someone watches.

### Two channels on one stream

```json
{
  "streams": {
    "nvr": {
      "name": "NVR",
      "channels": {
        "0": { "url": "rtsp://user:pass@192.168.1.20:554/Streaming/Channels/101", "audio": true },
        "1": { "url": "rtsp://user:pass@192.168.1.20:554/Streaming/Channels/201", "audio": true }
      }
    }
  }
}
```

Each channel is its own session. Editing one does not reconnect the
other. See [architecture.md](architecture.md).

### Watching from the internet

Forward TCP for the HTTP port. WebRTC media is separate.

On this binary, set the UDP range and the address browsers can reach:

```json
{
  "server": {
    "http_port": ":8083",
    "webrtc_port_min": 50000,
    "webrtc_port_max": 50100,
    "ice_candidates": ["203.0.113.7"]
  }
}
```

Forward that UDP range on the router. With a dynamic public IP, use a
TURN server, or change `ice_candidates` when the address changes.

The relay-based server can use one port instead of the range. Set
`webrtc_port` and omit `webrtc_port_min` and `webrtc_port_max`. The
binary on master ignores `webrtc_port`.

```json
{
  "server": {
    "http_port": ":8083",
    "webrtc_port": 8443,
    "ice_candidates": ["203.0.113.7"]
  }
}
```

That one number is both the UDP port and the TCP port. Forward both.

### Mobile networks and strict firewalls

Some networks allow neither inbound UDP nor an arbitrary TCP port. Run
a TURN server ([coturn](https://github.com/coturn/coturn)) and add it.
This binary reads these keys:

```json
{
  "server": {
    "ice_servers": [
      "stun:turn.example.com:3478",
      "turn:turn.example.com:443?transport=tcp"
    ],
    "ice_username": "camera",
    "ice_credential": "long-random-password"
  }
}
```

### RTSPS with a self-signed certificate

```json
{
  "streams": {
    "gate": {
      "channels": {
        "0": {
          "url": "rtsps://admin:secret@192.168.1.70:322/Streaming/Channels/102",
          "insecure_skip_verify": true,
          "audio": true
        }
      }
    }
  }
}
```

### Cameras without useful audio

`audio` false leaves the audio track out. G.711 audio (PCMA and PCMU)
is available starting with vdk v0.0.34, including MSE, HLS, and MP4.

```json
{ "streams": { "yard": { "channels": { "0": { "url": "rtsp://...", "audio": false } } } } }
```

### Playback token

```json
{ "server": { "token": { "enable": true, "backend": "http://127.0.0.1/file.php" } } }
```

`file.php` returns JSON `{"status":"1"}` or `{"status":"0"}`. The RTSP
server then expects the token on the URL:

```text
rtsp://127.0.0.1:5541/demo/0?token=you_key
```

## The web UI

The screens follow the RTSPtoWebRTC player. The header says RTSPtoWeb.
Page paths for these screens are not served yet. With `http_demo` true,
this tree still serves the files in `http_dir`.

**Stream list.** Each configured stream, and the channels under it.
Add and edit a stream from that list.

**Player.** One stage. The same picture plays over WebRTC, MSE, or HLS.
WebRTC and the stage are the RTSPtoWebRTC player: the channel list, a
badge (`CONNECTING`, `LIVE`, `OFFLINE`), the resolution, the tracks,
the bitrate, and the ICE state under the picture. Snapshot,
picture-in-picture, and fullscreen sit on the picture. The connection
log lists each step, which is the first place to look when a camera
fails. The player retries on its own.

**All cameras.** The RTSPtoWebRTC grid, with RTSPtoWeb in the header.
Every channel at once. Each tile is its own player.

**Docs.** A short page in the same UI, for the operator, not a second
manual.

**Phones.** One column. The video plays inline and muted so the browser
allows autoplay. The player buttons stay visible.

## Embedding a camera

The model is the RTSPtoWebRTC player. That player reads `embed=1`. With
the flag the page is the picture only: no header, no list, no log. Put
that page in an iframe. A wall of cameras is one iframe per player.

RTSPtoWebRTC serves this today. This server does not serve that path
yet:

```html
<iframe src="http://192.168.1.20:8083/stream/player/front-door?embed=1"
        style="width: 640px; aspect-ratio: 16 / 9; border: 0"
        allow="autoplay; fullscreen; picture-in-picture"></iframe>
```

A grid is the same iframe repeated, one `src` per channel. Allow
autoplay, fullscreen, and picture-in-picture, or the browser blocks
them inside the frame.

## Running in production

### systemd

`http_dir` has to reach the `web` files. The unit below assumes the
binary is installed as `RTSPtoWeb` and the demo files live beside the
config.

```ini
# /etc/systemd/system/rtsptoweb.service
[Unit]
Description=RTSPtoWeb
After=network-online.target
Wants=network-online.target

[Service]
ExecStart=/usr/local/bin/RTSPtoWeb -config /etc/rtsptoweb/config.json
WorkingDirectory=/etc/rtsptoweb
Restart=always
RestartSec=2
NoNewPrivileges=yes

[Install]
WantedBy=multi-user.target
```

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now rtsptoweb
journalctl -u rtsptoweb -f
```

The process exits on `SIGINT` or `SIGTERM`.

Set `http_login` and `http_password` before the port is reachable.
Management is closed by `http_login` and `http_password` together;
without both, the API has no basic auth. `http_auth` true puts the
demo pages under that same basic auth, including `/pages/player/hls`,
`/pages/player/mse`, `/pages/player/webrtc`, and `/pages/player/all`.
The streams themselves stay without basic auth: HLS, HLS-LL, MSE,
WebRTC, and save/mp4. `token.enable` protects those streams separately,
through RemoteAuthorization. Built-in TLS is `https`
true, plus `https_cert` and `https_key`, or `https_auto_tls` with
`https_auto_tls_name`.

### Behind a reverse proxy

A proxy can terminate TLS and add a password, and `http_port` can stay
on localhost. The proxy carries the page and signalling. WebRTC media
still uses the UDP range on this binary, or `webrtc_port` on the
relay-based server.

```nginx
server {
    listen 443 ssl;
    server_name cams.example.com;
    ssl_certificate     /etc/letsencrypt/live/cams.example.com/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/cams.example.com/privkey.pem;

    auth_basic           "Cameras";
    auth_basic_user_file /etc/nginx/cams.htpasswd;

    location / {
        proxy_pass http://127.0.0.1:8083;
        proxy_set_header Host $host;
    }
}
```

Caddy does the same in three lines:

```
cams.example.com {
    basicauth { admin <bcrypt-hash> }
    reverse_proxy 127.0.0.1:8083
}
```

An HTTP tunnel carries the page, not the media.

## Troubleshooting

Open the connection log on the player first. `"debug": true` on a
channel logs the source dialogue. On the relay-based server the
defaults are dial 3s, codecs 10s, silence 20s, idle 20s, and a 1s pause
before the next dial. Any packet keeps that session up. Details are in
[architecture.md](architecture.md).

| Symptom | Cause | Fix |
|---|---|---|
| process exits at once, `ReadFile` or `Unmarshal` in the log | missing or invalid `config.json` | run from the directory that contains the file, or pass `-config` |
| dial timeout, connection refused | wrong address, camera off, or a firewall | `ffprobe` the URL from the server |
| 401 from the camera | wrong password, or a character that was not percent-encoded | encode `@`, `:`, `#`, `/` |
| `rtsps` fails on the certificate | the camera certificate is not issued for that host | `insecure_skip_verify` true, or use `rtsp://` on a trusted LAN |
| the URL is rejected | the scheme is not `rtsp`, `rtsps`, or `rtmp` | change the URL |
| the channel stays offline until somebody opens it | `on_demand` is true | set `on_demand` false to keep the session up |
| long wait before the first picture | on-demand session plus a long GOP | `on_demand` false, or an I-frame interval of 1–2 s |
| on the relay-based server, the session drops and dials again about 20 s after the camera goes quiet | silence timeout: no packet arrived | the camera has to keep sending packets; the next dial waits 1 s |
| picture without audio | `audio` is false | `"audio": true`. G.711 (PCMA and PCMU) is available starting with vdk v0.0.34, including MSE, HLS, and MP4 |
| H.265 / HEVC does not play | the viewer skipped a codec vdk v0.0.34 already muxes | MSE, HLS, HLS-LL, MP4 recording, and WebRTC when the offer includes H265 must show it. A browser offer without H265 has no WebRTC video. There is no RTSP server. The dependency stays `github.com/deepch/vdk` v0.0.34 and that repository is not changed. |
| WebRTC works on the LAN and fails from the internet | media does not use the HTTP port | `webrtc_port_min` / `webrtc_port_max` and `ice_candidates` on this binary; `webrtc_port` on the relay-based server |
| an RTSP client gets 461 | the RTSP server accepts interleaved TCP only | request `RTP/AVP/TCP` with `interleaved` |
| black picture, audio fine | the browser cannot decode the profile (4:4:4, 10-bit) | H.264 4:2:0; ffmpeg: `-pix_fmt yuv420p` |
| stutter, frames out of order | B-frames | turn off B-frames on the camera; ffmpeg: `-bf 0` |

`udp` in the file does nothing on this binary. On the relay-based
server it defaults to false, and true asks for RTP over UDP from the
start.
