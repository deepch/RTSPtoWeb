# Server Settings

Open `/ui/settings` with the web UI enabled. Saving requires configured HTTP Basic credentials and a configuration path that supports atomic replacement. Use HTTPS when managing a remote installation. Restart manually to apply saved changes. The UI shows the pending values until then.

## Compatibility with master

All keys below belong to `server` in config.json.

| Group | Keys | Editing |
| --- | --- | --- |
| Logging | `log_level` | Server Settings |
| ICE | `ice_servers`, `ice_username`, `ice_credential`, `ice_candidates` | Server Settings |
| WebRTC UDP range | `webrtc_port_min`, `webrtc_port_max` | Server Settings |
| UI and HTTP | `http_demo`, `http_login`, `http_password`, `http_auth`, `http_port` | File only |
| HTTPS | `https`, `https_port`, `https_cert`, `https_key`, `https_auto_tls`, `https_auto_tls_name` | File only |
| Viewer authorization | `token.enable`, `token.backend` | File only |
| Retired | `debug`, `http_debug`, `http_dir`, `rtsp_port` | Ignored. Use log_level and the embedded UI. RTSP restreaming was removed. |

The refactor also supports `webrtc_port` as an alternative to a range, plus `save_max_duration`, `save_max_per_channel` and `save_max_total` in the editor. Configure `cross_origin_domains` in the file. The obsolete `server.defaults` remains ignored. Use top-level `channel_defaults` for source options.

## ICE behavior

- Enter one URL per line. The server passes the entire list to vdk webrtcv4 and Pion. All TURN URLs share a username and password. Use trusted providers and separate credentials from URLs.
- A blank password keeps the stored value. Enter a replacement to rotate it. Remove TURN URLs before choosing **Clear saved TURN password**. The settings response reports only whether a password exists.
- Browsers get only validated `stun:` URLs. A missing or null list retains the old browser default of `stun:stun.l.google.com:19302`. An explicit empty array disables external ICE servers on both sides. A TURN-only list leaves the browser with local candidates. Browser-side TURN would require a separate source of short-lived credentials.
- `ice_candidates` is a list of public IP addresses for server-side host candidate rewriting behind NAT. Leave it empty for local candidates.
