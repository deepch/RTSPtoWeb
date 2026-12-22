# HTTP and playback API

[Overview](../README.md) · [Guide](guide.md) · [Architecture](architecture.md)

Use the same origin as the UI. Management POST bodies require Content-Type application/json. For an authenticated installation, add `-u "$USER"` to curl and enter the password at the prompt. Use HTTPS beyond localhost. Paths below assume URL-safe IDs.

## First stream

Run against the empty [local example](../README.md#quick-start) with the [test publisher](guide.md#first-run-without-a-camera) running. These calls persist a new stream in the selected configuration file.

```bash
base=http://127.0.0.1:8083
channel=$base/stream/gate/channel/0
curl -fsS -H 'Content-Type: application/json' \
  -d '{"name":"Gate","channels":{"0":{"url":"rtsp://127.0.0.1:19554/demo","on_demand":true}}}' \
  "$base/stream/gate/add"
curl -fsS "$base/streams"
curl -fsS "$channel/info"
curl -fsS "$channel/codec"
curl -fsS "$channel/hls/live/index.m3u8"
curl -fsS "$channel/hlsll/live/index.m3u8"
```

The add response is `{"status":1,"payload":"success"}`. The list payload maps stream IDs to objects. Channel status 1 means the source is online. Info adds viewers, bitrate and last_error. On-demand sources may still be idle at the first info request.

## Finish a classic HLS presentation

Once the regular HLS playlist is playing, an administrator can end it for **all** its viewers.

```bash
curl -fsS -H 'Content-Type: application/json' -d '{}' "$channel/hls/end"
curl -fsS "$channel/hls/live/index.m3u8"
```

The final window of complete segments includes `#EXT-X-ENDLIST`. It stays readable for the HLS idle timeout (30 seconds by default). Allow players to drain before deleting or editing the channel, which discards the window immediately. After expiry another playlist request starts a new session if the channel still exists. A missing session returns 404 and a warming playlist returns 503. LL-HLS, WebRTC and MSE continue independently.

## Streams and channels

Use `S=/stream/{uuid}` and `C=/stream/{uuid}/channel/{channel}`. Substitute the actual path for each letter.

| Method | Path | Body or effect |
|---|---|---|
| GET | `/streams` | All configured streams |
| GET | `S/info`, `C/info` | Configuration and runtime state |
| GET | `C/codec` | Wait for track metadata |
| POST | `S/add`, `S/edit` | Full stream including channels |
| POST | `C/add`, `C/edit` | One channel object, e.g. `{"url":"rtsp://192.0.2.10/live","on_demand":true}` |
| GET | `S/reload`, `C/reload` | Reconnect without saving |
| DELETE | `S/delete`, `C/delete` | Remove the stream or channel |
| POST | `/streams/multi/control/add` | `{"streams":{"gate":{"channels":{"0":{"url":"rtsp://192.0.2.10/live"}}}}}` |
| POST | `/streams/multi/control/delete` | Array of IDs, e.g. `["gate"]` |

Stream edit replaces the entire channel map. Omitted channels disappear. Returning an unchanged masked password retains the stored password. Batch responses include per-stream results. Inspect each result even on HTTP 200.

## Video endpoints

| Method | Path | Contract |
|---|---|---|
| GET | `C/hls/live/index.m3u8` | HLS playlist and relative media URLs |
| GET | `C/hlsll/live/index.m3u8` | LL-HLS playlist with parts and blocking reload |
| GET with WebSocket upgrade | `C/mse` | Binary codec message, initialization segment, fMP4 fragments |
| POST | `C/webrtc` | Form field `data` contains base64 SDP offer, response is raw base64 SDP answer |
| GET | `C/save/mp4/fragment/10s` | Start a recording in save/ and return `await save started` |
| GET | `C/poster.jpg` | JPEG from a configured ONVIF camera with #638 |

For MSE, check the first byte for 9. Decode the rest as the codec string for a video/mp4 SourceBuffer. Queue later messages in order and wait for updateend between appends. Use wss on HTTPS. For WebRTC the browser offers receive-only tracks. See the [actual browser implementation](../web/static/js/app.js).

The built-in player at `/ui/player/{mode}/{uuid}/{channel}` accepts `mse`, `webrtc`, `hls`, `hlsll` and `all`. For example, open <http://127.0.0.1:8083/ui/player/all/gate/0>. Use the [embed example](../README.md#api) for a single mode.

## Server settings

GET `/server/settings` returns the editable subset and pending state. POST a partial JSON object with the matching Origin and `X-RTSPtoWeb-Settings: 1`. The server requires configured Basic credentials and a writable file, rejects unknown keys and validates before saving. For example, from a signed-in settings page in a disposable deployment, change the next startup log level.

```js
const response = await fetch('/server/settings', {
  method: 'POST',
  headers: {'Content-Type': 'application/json', 'X-RTSPtoWeb-Settings': '1'},
  body: JSON.stringify({log_level: 'info'})
})
if (!response.ok) throw new Error(await response.text())
```

Restart manually. See [settings and password semantics](server-settings.md).

## ONVIF and RTMP push

The combined build includes [#638](https://github.com/deepch/RTSPtoWeb/pull/638) and [#639](https://github.com/deepch/RTSPtoWeb/pull/639). On authorized networks only, POST `/onvif/discover` with `{}` to [discover devices](guide.md#discover-cameras). Both Basic Auth credentials must be configured. Cross-site browser searches return 403. A concurrent search returns 429. Cancel by aborting the request. Each result includes a name and address, with optional `model`, `endpoint`, `xaddr` and `added` fields. POST `/onvif/profiles` with host, user and password to request profiles and RTSP URIs. Send credentials only over a protected connection.

GET `C/push` lists indexed targets. POST `C/push/add` or `C/push/{index}/edit` with `{"url":"rtmps://example.org/app/key","audio":"auto"}`. DELETE `C/push/{index}/delete` removes one. Re-read indices after removal. A masked key returned unchanged retains the original. Audio modes are auto (AAC or silence), camera (camera AAC only), silent and none. Targets keep on-demand sources connected. Inspect status.state, bytes and bitrate for each target.

## Compatibility

Use the HTTP status and JSON status together. Management errors typically have `{"status":0,"payload":"..."}`. Handle malformed input (400), missing authentication (401), refused access (403), unknown resources (404), duplicates (409), oversized bodies (413), wrong content type (415), recording limits (429) and unavailable codecs (503). Settings errors can be plain text. Media success responses use protocol-specific formats. Older clients expecting HTTP 200 for every error need updating. RTSP output was removed.

## Protecting video: use the token, not Basic Auth

`http_login` and `http_password` close the management API (and the UI with
`http_auth`), but not the video routes: WebRTC, MSE, HLS, LL-HLS and
`save/mp4` are open, as in master. To restrict who can watch, enable the
token backend (`server.token.enable` and `server.token.backend`); every
video request, HLS segments and LL-HLS parts included, then asks it.

## Token backend cache

A granted answer of the token backend (`{"status":"1"}`) is reused for
`server.token.cache_ttl` (a Go duration, default `"10s"`; `"0"` turns the
cache off). LL-HLS asks for parts several times a second per viewer, so
without the cache every one of those requests would call the backend.

The cache key is proto, stream, channel, token and client ip. Refusals,
backend errors and requests without a token are never cached. The cache
holds at most 10000 entries; the oldest go first.

**A revoked token keeps working for up to `cache_ttl`.** Set a shorter
`cache_ttl`, or `"0"`, if revocation must take effect at once.

## Client ip and `trusted_proxies`

The `ip` sent to the token backend is taken from `X-Forwarded-For` or
`X-Real-IP` only when the request comes from a trusted proxy:

```json
"server": { "trusted_proxies": ["127.0.0.1/32", "::1/128", "10.0.0.0/8"] }
```

- Missing: `["127.0.0.1/32", "::1/128"]`, so nginx on the same host works.
- `[]`: nobody is trusted; the ip is always the peer address.
- Entries are CIDRs or single IPs; an invalid entry stops the server at load.

From a trusted peer, `X-Forwarded-For` is read from right to left, trusted
proxies are skipped and the first untrusted address is the client (the
leftmost one when all are trusted). A malformed entry stops the walk and the
peer address is used. `X-Real-IP` is read only when `X-Forwarded-For` is
empty. Master believed these headers from any client.

## GET delete and reload

`GET /stream/{uuid}/delete`, `GET /stream/{uuid}/channel/{channel}/delete`,
`GET /stream/{uuid}/reload` and `GET /stream/{uuid}/channel/{channel}/reload`
are kept for master clients; `POST` and `DELETE` work for delete as well.
Because a page on another site can make the browser send such a GET with the
viewer's Basic Auth, these GET routes answer `403` in the envelope
(`{"status":0,"payload":"cross-site request refused"}`) when:

- `Sec-Fetch-Site` is `cross-site`, or
- there is no `Sec-Fetch-Site` and `Origin` (or else `Referer`) names
  another host.

Hosts listed in `cross_origin_domains` count as own. Requests without these
headers (curl, scripts, Home Assistant) work as in master.

## Runnable examples

After creating the gate stream above, open the local HTML files for [MSE](../docs/examples/mse/index.html), [WebRTC](../docs/examples/webrtc/index.html), [HLS](../docs/examples/hls/index.html) or [LL-HLS](../docs/examples/hlsll/index.html). They assume a local server with the UI enabled, default cross-origin policy and no viewer token. The playlist examples load the bundled HLS library from the server. For production use same-origin URLs and configure viewer authorization.

## Viewer sessions

Use management authentication for both calls. Protect the management API before exposing it. Each MSE WebSocket and negotiated WebRTC peer gets a temporary ID, including peers waiting for ICE. The response contains only `id`, `stream`, `channel` and `mode` (MSE or WEBRTC). HLS requests are stateless and RTSP is an input.

```bash
curl -fsS "$base/clients"
# Use one ID from the response
curl -fsS -X DELETE "$base/client/delete/$id"
```

Disconnecting one session leaves the channel running. A player with automatic retry can reconnect under a new ID. Revoke authorization separately to block future access. For channel health and subscriber counts including internal consumers, use the channel info endpoint.

## JPEG without ONVIF

For H.264 or HEVC, set `RTSPTOWEB_SNAPSHOT_FFMPEG` to an absolute path to a trusted, patched FFmpeg executable on the server and restart. This is optional and disabled by default. The stock container does not include FFmpeg. Use a restricted service account and enable video authorization before exposing the route.

```bash
curl -fsS "$channel/snapshot.jpg" -o frame.jpg
```

The endpoint uses the same `poster` token permission and concurrency limit as ONVIF stills. It decodes one available keyframe from the relay with a 12-second deadline and an 8 MiB JPEG limit. A cached GOP may supply an earlier frame. The decoder receives compressed media through stdin without camera URLs or inherited credentials. For the exact frame currently displayed use the standalone player's snapshot button.
