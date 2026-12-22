# RTSPtoWeb API

  * [Streams](#streams)
    * [List streams](#list-streams)
    * [Add a stream](#add-a-stream)
    * [Update a stream](#update-a-stream)
    * [Reload a stream](#reload-a-stream)
    * [Get stream info](#get-stream-info)
    * [Delete a stream](#delete-a-stream)
  * [Channels](#channels)
    * [Add a channel to a stream](#add-a-channel-to-a-stream)
    * [Update a stream channel](#update-a-stream-channel)
    * [Reload a stream channel](#reload-a-stream-channel)
    * [Get stream channel info](#get-stream-channel-info)
    * [Get stream channel codec](#get-stream-channel-codec)
    * [Delete a stream channel](#delete-a-stream-channel)
  * [RTMP push](#rtmp-push)
    * [List push targets](#list-push-targets)
    * [Add a push target](#add-a-push-target)
    * [Update a push target](#update-a-push-target)
    * [Delete a push target](#delete-a-push-target)
  * [Video endpoints](#video-endpoints)
    * [HLS](#hls)
    * [HLS-LL](#hls-ll)
    * [MSE](#mse)
    * [WebRTC](#webrtc)
    * [RTSP](#rtsp)

## Streams

### List streams

#### Request

`GET /streams`

```bash
curl http://demo:demo@127.0.0.1:8083/streams
```

#### Response

```json
{
    "status": 1,
    "payload": {
        "demo1": {
            "name": "test video",
            "channels": {
                "0": {
                    "name": "ch1",
                    "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                    "on_demand": true,
                    "debug": false,
                    "status": 0
                },
                "1": {
                    "name": "ch2",
                    "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                    "on_demand": true,
                    "debug": false,
                    "status": 0
                }
            }
        },
        "demo2": {
            "name": "test video",
            "channels": {
                "0": {
                    "name": "ch1",
                    "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                    "on_demand": true,
                    "debug": false,
                    "status": 0
                },
                "1": {
                    "name": "ch2",
                    "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                    "on_demand": true,
                    "debug": false,
                    "status": 0
                }
            }
        }
    }
}
```

### Add a stream

#### Request

`POST /stream/{STREAM_ID}/add`

```bash
curl \
  --header "Content-Type: application/json" \
  --request POST \
  --data '{
              "name": "test video",
              "channels": {
                  "0": {
                      "name": "ch1",
                      "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                      "on_demand": true,
                      "debug": false,
                      "status": 0
                  },
                  "1": {
                      "name": "ch2",
                      "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                      "on_demand": true,
                      "debug": false,
                      "status": 0
                  }
              }
          }' \
  http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/add
```

#### Response

```json
{
    "status": 1,
    "payload": "success"
}
```

### Update a stream

#### Request

`POST /stream/{STREAM_ID}/edit`

```bash
curl \
  --header "Content-Type: application/json" \
  --request POST \
  --data '{
              "name": "test video",
              "channels": {
                  "0": {
                      "name": "ch1",
                      "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                      "on_demand": true,
                      "debug": false,
                      "status": 0
                  },
                  "1": {
                      "name": "ch2",
                      "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                      "on_demand": true,
                      "debug": false,
                      "status": 0
                  }
              }
          }' \
  http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/edit
```

#### Response

```json
{
    "status": 1,
    "payload": "success"
}
```

### Reload a stream

#### Request

`GET /stream/{STREAM_ID}/reload`

```bash
curl http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/reload
```

#### Response

```json
{
    "status": 1,
    "payload": "success"
}
```

### Get stream info

#### Request

`GET /stream/{STREAM_ID}/info`

```bash
curl http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/info
```

#### Response

```json
{
    "status": 1,
    "payload": {
        "name": "test video",
        "channels": {
            "0": {
                "name": "ch1",
                "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                "on_demand": true,
                "debug": false,
                "status": 0
            },
            "1": {
                "name": "ch2",
                "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
                "on_demand": true,
                "debug": false,
                "status": 0
            }
        }
    }
}
```

### Delete a stream

#### Request

`GET /stream/{STREAM_ID}/delete`

```bash
curl http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/delete
```

#### Response

```json
{
    "status": 1,
    "payload": "success"
}
```

## Channels

### Add a channel to a stream

#### Request

`POST /stream/{STREAM_ID}/channel/{CHANNEL_ID}/add`

```bash
curl \
  --header "Content-Type: application/json" \
  --request POST \
  --data '{
              "name": "ch4",
              "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
              "on_demand": false,
              "debug": false,
              "status": 0
          }' \
  http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/add
```

#### Response

```json
{
    "status": 1,
    "payload": "success"
}
```

### Update a stream channel

#### Request

`POST /stream/{STREAM_ID}/channel/{CHANNEL_ID}/edit`

```bash
curl \
  --header "Content-Type: application/json" \
  --request POST \
  --data '{
              "name": "ch4",
              "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
              "on_demand": true,
              "debug": false,
              "status": 0
          }' \
  http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/edit
```

#### Response

```json
{
    "status": 1,
    "payload": "success"
}
```

### Reload a stream channel

#### Request

`GET /stream/{STREAM_ID}/channel/{CHANNEL_ID}/reload`

```bash
curl http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/reload
```

#### Response

```json
{
    "status": 1,
    "payload": "success"
}
```

### Get stream channel info

#### Request

`GET /stream/{STREAM_ID}/channel/{CHANNEL_ID}/info`

```bash
curl http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/info
```

#### Response

```json
{
    "status": 1,
    "payload": {
        "name": "ch4",
        "url": "rtsp://admin:admin@{YOUR_CAMERA_IP}/uri",
        "on_demand": false,
        "debug": false,
        "status": 1
    }
}
```

### Get stream channel codec

#### Request
`GET /stream/{STREAM_ID}/channel/{CHANNEL_ID}/codec`

```bash
curl http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/codec
```

#### Response
```json
{
    "status": 1,
    "payload": [
        {
            "Record": "AU0AFP/hABRnTQAUlahQfoQAAAMABAAAAwCiEAEABGjuPIA=",
            "RecordInfo": {
                "AVCProfileIndication": 77,
                "ProfileCompatibility": 0,
                "AVCLevelIndication": 20,
                "LengthSizeMinusOne": 3,
                "SPS": [
                    "Z00AFJWoUH6EAAADAAQAAAMAohA="
                ],
                "PPS": [
                    "aO48gA=="
                ]
            },
            "SPSInfo": {
                "ProfileIdc": 77,
                "LevelIdc": 20,
                "MbWidth": 20,
                "MbHeight": 15,
                "CropLeft": 0,
                "CropRight": 0,
                "CropTop": 0,
                "CropBottom": 0,
                "Width": 320,
                "Height": 240
            }
        }
    ]
}
```

### Delete a stream channel

#### Request

`GET /stream/{STREAM_ID}/channel/{CHANNEL_ID}/delete`

```bash
curl http://demo:demo@127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/delete
```

#### Response
```json
{
    "status": 1,
    "payload": "success"
}
```

## RTMP push

A channel can be published to RTMP servers such as YouTube Live or Twitch.
The targets are stored per channel in `config.json`:

```json
"channels": {
    "0": {
        "url": "rtsp://user:password@192.168.1.10/stream1",
        "push": [
            {"url": "rtmp://a.rtmp.youtube.com/live2/YOUR-STREAM-KEY", "audio": "auto"},
            {"url": "rtmp://live.twitch.tv/app/YOUR-STREAM-KEY", "audio": "none"}
        ]
    }
}
```

`url` is `rtmp://` or `rtmps://` with the stream key as the last path element.
`audio` is `auto` (default: the camera's AAC, or a silent AAC track when the
camera has none, since YouTube needs audio), `camera` (the camera's AAC or no
audio), `silent` or `none`. A pushed channel stays connected to the camera
even with `on_demand`. Every target reconnects by itself after errors.

The stream key is masked as `***` in every API answer, like camera passwords:
`rtmp://a.rtmp.youtube.com/live2/***`. Sending such a URL back unchanged keeps
the stored key; a masked key for any other address is refused with 400.
Channel and stream `edit` keep the stored targets when the body has no `push`
key; `"push": []` removes them.

Changing targets through these endpoints restarts only the targets that
changed; the camera and its viewers stay connected. The endpoints need Basic
Auth when it is configured, and a POST needs `Content-Type: application/json`.

### List push targets

`GET /stream/{STREAM_ID}/channel/{CHANNEL_ID}/push`

```json
{
    "status": 1,
    "payload": [
        {
            "index": 0,
            "url": "rtmp://a.rtmp.youtube.com/live2/***",
            "audio": "auto",
            "status": {
                "state": "live",
                "since": "2026-12-14T17:43:26.999818+03:00",
                "video": "H.264 1920×1080",
                "audio": "silent AAC",
                "bytes": 23514040,
                "bitrate": 2601248,
                "sessions": 1
            }
        }
    ]
}
```

`status.state` is `connecting`, `live` or `error` (retrying; `error` holds
the last error). `video` and `audio` describe what is sent, `bytes` and
`bitrate` (bit/s) the current connection, `sessions` the connections made.

### Add a push target

`POST /stream/{STREAM_ID}/channel/{CHANNEL_ID}/push/add`

```bash
curl -X POST -H 'Content-Type: application/json' \
  -d '{"url": "rtmp://a.rtmp.youtube.com/live2/YOUR-STREAM-KEY", "audio": "auto"}' \
  http://127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/push/add
```

### Update a push target

`POST /stream/{STREAM_ID}/channel/{CHANNEL_ID}/push/{INDEX}/edit` with the
same body. `{"url": "rtmp://a.rtmp.youtube.com/live2/***", "audio": "none"}`
changes the audio and keeps the key.

### Delete a push target

`GET`, `POST` or `DELETE /stream/{STREAM_ID}/channel/{CHANNEL_ID}/push/{INDEX}/delete`

The changes answer `{"status": 1, "payload": "success"}`; an unknown index is
404 `push target not found`, an invalid target 400.

## Video endpoints

### HLS

`GET /stream/{STREAM_ID}/channel/{CHANNEL_ID}/hls/live/index.m3u8`

```bash
curl http://127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/hls/live/index.m3u8
```

```bash
ffplay http://127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/hls/live/index.m3u8
```

### HLS-LL

`GET /stream/{STREAM_ID}/channel/{CHANNEL_ID}/hlsll/live/index.m3u8`

```bash
curl http://127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/hlsll/live/index.m3u8
```

```bash
ffplay http://127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/hlsll/live/index.m3u8
```

### MSE

`/stream/{STREAM_ID}/channel/{CHANNEL_ID}/mse?uuid={STREAM_ID}&channel={CHANNEL_ID}`

```
ws://127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/mse?uuid={STREAM_ID}&channel={CHANNEL_ID}
```

NOTE: Use `wss` for a secure connection.

### WebRTC

`/stream/{STREAM_ID}/channel/{CHANNEL_ID}/webrtc`

```
http://127.0.0.1:8083/stream/{STREAM_ID}/channel/{CHANNEL_ID}/webrtc
```

#### Request

The request is an HTTP `POST` with a FormData parameter `data` that is a base64 encoded SDP offer (e.g. `v=0...`) from a WebRTC client.

#### Response

The response is a base64 encoded SDP Answer.

### RTSP

`/{STREAM_ID}/{CHANNEL_ID}`

```
rtsp://127.0.0.1:{RTSP_PORT}/{STREAM_ID}/{CHANNEL_ID}
```

```bash
ffplay -rtsp_transport tcp rtsp://127.0.0.1/{STREAM_ID}/{CHANNEL_ID}
```
