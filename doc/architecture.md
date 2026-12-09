# Architecture

How RTSPtoWeb keeps one camera session per channel and fans it out to
MSE, WebRTC, HLS, HLS-LL, an MP4 recording, and the RTSP server. Setup
is in the [guide](guide.md).

The dependency is `github.com/deepch/vdk` **v0.0.34**. Timeouts and
owners below are that tag.

- [The big picture](#the-big-picture)
- [One hub per channel](#one-hub-per-channel)
- [Who owns what](#who-owns-what)
- [Viewers](#viewers)
- [Timeouts](#timeouts)
- [Module](#module)

## The big picture

A stream in `config.json` has many channels. Each channel has its own
`relay.Hub`. The camera is that hub's source. Viewers subscribe to the
hub and receive `av.Packet` values.

```mermaid
flowchart LR
    subgraph cfg["config.json"]
        direction TB
        s["stream id"]
        c0["channel 0"]
        c1["channel 1"]
        s --> c0
        s --> c1
    end

    subgraph proc["one process"]
        direction TB
        h0["relay.Hub<br/>name = stream id + channel id"]
        h1["relay.Hub<br/>name = stream id + channel id"]
        q0[("GOP queue<br/>av/pubsub")]
        q1[("GOP queue<br/>av/pubsub")]
        h0 --> q0
        h1 --> q1
    end

    subgraph viewers["viewers of one channel"]
        direction TB
        mse["MSE<br/>format/mse"]
        rtc["WebRTC<br/>format/webrtcv4"]
        hls["HLS<br/>format/ts"]
        ll["HLS-LL<br/>format/hls"]
        mp4["MP4 recording<br/>format/mp4"]
        rtsp["RTSP server<br/>in the application"]
    end

    cam0["camera"] -- "rtsp, rtsps, or rtmp" --> h0
    cam1["camera"] -- "rtsp, rtsps, or rtmp" --> h1
    q0 --> mse
    q0 --> rtc
    q0 --> hls
    q0 --> ll
    q0 --> mp4
    q0 --> rtsp
```

The relay name is the stream id plus the channel id. `demo` channel `0`
is one hub; `demo` channel `1` is another. The server never decodes or
re-encodes. It depacketizes each camera into whole frames and packetizes
again for each viewer.

## One hub per channel

`relay.Hub` has no public delete. `Add` of an existing name fails. A
channel that must change is not edited inside the hub.

Edit, delete, and reload do this:

1. Cancel that channel's hub context.
2. Wait until the hub stops.
3. Create another hub and `Add` the channel again.

The context passed to `NewHub` belongs to that channel. One
process-wide hub would reconnect every camera when one URL changes,
because cancelling the shared context stops every worker, and there is
no other way to drop a name.

An always-on channel (`on_demand` false) dials at start and stays
connected. An on-demand channel dials when the first viewer asks and
drops the source after it has been idle. The GOP queue (`av/pubsub`)
keeps the packets since the last key frame so a new viewer can start
there.

## Who owns what

| Piece | Owns | Does not own |
|---|---|---|
| `av/relay` | the source session, reconnect, on-demand, the GOP queue (`av/pubsub`), fan-out of `av.Packet` | HTTP, the RTSP server, muxers |
| `format/rtsp` | the RTSP and RTSPS client inside `relay.DialRTSP` | the RTSP server |
| the application | `config.json`, HTTP, classic HLS segments, the RTSP server, the RTMP source | the GOP queue |
| `format/webrtcv4` | one WebRTC peer | the camera session |
| `format/mse` | one MSE websocket | the camera session |
| `format/ts` | MPEG-TS bytes for classic HLS | the playlist, the segment clock |
| `format/hls` | one Low-Latency HLS muxer per channel | classic HLS |
| `format/mp4` | the MP4 recording | the live players |
| `format/rtmp` | the RTMP client, behind an application `relay.Source` | reconnect and fan-out |

`DialRTSP` uses `format/rtsp`. It does not use `format/rtspv2`. There is
no raw RTP and no `OutgoingProxy`.

Source URLs:

- `rtsp://` and `rtsps://` are `relay.DialRTSP`.
- `rtmp://` is an application `relay.Source` around `format/rtmp`.
- Any other scheme is an error.

`av/relay` hands out `av.Packet` and `av.CodecData`. Each viewer muxes
those.

## Viewers

### WebRTC

WebRTC is `format/webrtcv4`. Signalling stays on the HTTP port. Media
does not.

The viewer subscribes only after the peer is connected, so the first
frame is a keyframe from the GOP cache. Packets sent before the
handshake would be missed, and a viewer that starts mid-GOP cannot
decode.

### MSE

MSE is `format/mse`. It writes fMP4 over a websocket. The same GOP rule
applies: the subscriber starts at a keyframe.

### Classic HLS

Classic HLS is MPEG-TS written by the application with `format/ts`. The
application cuts a segment on a keyframe and the playlist names
`segment/{seq}/file.ts`.

Each segment is written once, when it is cut, and that buffer is what
the HTTP handler sends. The server does not keep a buffer of packets
and remux them on every request.

### HLS-LL

HLS-LL is one `format/hls.Muxer` per channel (fMP4, parts). Its playlist
names `init.mp4`, `seg/{msn}.m4s`, and `part/{msn}.{part}.m4s`.

The old `segment/` and `fragment/` URLs under the LL prefix are not
kept. The muxer serves those names, and `playlist()` is not exported,
so the application cannot rewrite the playlist to the old paths.

### MP4 recording

MP4 recording is `format/mp4`. It subscribes like any other viewer and
writes a file. It is not the HLS muxer.

### RTSP server

The RTSP server stays in the application. It answers OPTIONS, DESCRIBE,
SETUP, PLAY, and TEARDOWN. SETUP accepts interleaved TCP only.
Anything else gets 461.

SDP and RTP are built from `av.CodecData` and `av.Packet`.

`format/rtspv2.Server` is a stub: `WritePacket` and `handleConn` are
empty. `format/rtspv2.Proxy` only writes the original interleaved
bytes, which relay does not provide. Neither is used.

## Timeouts

These are the `av/relay` defaults on v0.0.34. A stream stays up while
any packet arrives. Silence is the time since the last packet.

| What | Default | Where |
|---|---|---|
| Dial the camera | 3 s | `DialRTSP` |
| Codecs (DESCRIBE through PLAY, and a viewer waiting) | 10 s | `DialRTSP`, `Options.CodecTimeout` |
| Silence, then reconnect | 20 s | `Options.PacketTimeout` |
| On-demand idle, then disconnect | 20 s | `Options.IdleTimeout` |
| Pause before the next dial | 1 s | `Options.RetryDelay` |

After a failure the hub waits 1 second and dials again.

## Module

`github.com/deepch/vdk` **v0.0.34**. Not v0.0.33 and not master.

v0.0.33 and v0.0.34 have the same `av/relay` and `format/webrtcv4` API.
v0.0.34 is required because G.711 (PCMA/PCMU) in fMP4, MP4, and HLS
arrived in that tag. On v0.0.33, MSE, HLS-LL, and MP4 recording would
drop that audio. WebRTC already played G.711 through `webrtcv4` before
that tag.
