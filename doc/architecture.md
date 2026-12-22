# How a frame reaches the browser

[Overview](../README.md) · [Guide](guide.md) · [API](api.md)

## Data flow

```mermaid
flowchart TD
  A["Camera or encoder"] --> B["internal/source"]
  B --> C["vdk relay per channel"]
  C --> D["WebRTC peer"]
  C --> E["MSE socket"]
  C --> F["Shared HLS session"]
  C --> G["MP4 recording"]
  D --> H["Browser"]
  E --> H
  F --> H
  G --> I["save directory"]
```

The registry maps a stream ID and channel ID to one source lifecycle. Six tiles watching one channel share the upstream connection, but each WebRTC peer and MSE socket has its own output. A second channel on the same camera is a separate source. The server repackages packets without decoding the picture.

| Boundary | Responsibility |
|---|---|
| [Configuration](../internal/config/config.go) | Parse and validate JSON, apply defaults and save changes. |
| [Registry](../internal/streams/registry.go) | Add, replace, stop and reload streams and channels. |
| [Source](../internal/source/dial.go) | Select the dialer by scheme. RTSP uses vdk av/relay and format/rtsp. |
| [Server](../internal/server/server.go) | Separate management authentication from viewer authorization and register protocol handlers. |
| [Browser](../web/static/js/wall.js) | Track tile identity, selected source and saved layouts. |
| [Player](../web/static/js/app.js) | Own network and decoder resources for one playback instance. |

## Starting playback

```mermaid
sequenceDiagram
  participant B as Browser
  participant S as HTTP server
  participant C as Channel
  participant R as RTSP camera
  B->>S: Open MSE WebSocket
  S->>C: Request tracks
  opt On demand and idle
    C->>R: Connect and start playback
  end
  R-->>C: Codec data and packets
  C-->>S: Tracks and subscription
  S-->>B: Codec message and initialization segment
  loop While subscribed
    S-->>B: Fragmented MP4
  end
  B->>S: Close socket
  S->>C: Release subscription
```

WebRTC uses an SDP exchange instead. Once the peer connects it subscribes to the relay. The cached group of pictures can supply a keyframe to a new viewer. Changes in codec parameters can require a new decoder configuration. See [WebRTC](../internal/server/webrtc.go) and [MSE](../internal/server/mse.go).

## Lifetime and timeouts

- Persistent channels start independently of viewers. On-demand channels start when needed and normally stop after 20 seconds without subscribers. HLS sessions and active recordings can keep the source subscribed after a tab closes.
- In vdk v0.0.35 the relay retries after one second and treats 20 seconds of packet silence as a timeout by default. Per-channel retry and packet timeout settings override these timers. Initial RTSP dial and setup have separate limits.
- [HLS](../internal/server/hls.go) starts lazily. Ordinary HLS and LL-HLS share a session per channel. The first playlist waits for enough media. Subsequent low-latency requests can block until a part arrives.
- [Recordings](../internal/server/mp4.go) have independent duration and concurrency limits. A successful request acknowledges a background job. Allow shutdown to finish the MP4 index before terminating the process.

## Network paths

HTTP carries management requests, playlists, segments and signalling. MSE upgrades to a WebSocket. WebRTC negotiates its own media path using ICE. The fixed port multiplexes UDP and ICE-TCP. The browser does not receive saved TURN credentials.

The combined build also uses deepch/onvif for device operations in [#638](https://github.com/deepch/RTSPtoWeb/pull/638). Profile selection supplies a source URL. The media path still uses the normal channel. [#639](https://github.com/deepch/RTSPtoWeb/pull/639) adds outbound RTMP subscribers with independent target state.
