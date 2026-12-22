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

## Encrypt configuration on disk

Set `RTSPTOWEB_CONFIG_KEY` to a base64-encoded random 32-byte key in the service environment. Store the key separately in a secret manager, restrict process access and keep a recovery copy. Losing the key loses access to the file. The entire document, including camera URLs, is authenticated and encrypted with AES-256-GCM. This protects stored bytes only. Management access, backups, logs and process memory still need protection.

To migrate, stop writes and use a **new, missing path** in a private directory. In a shell without tracing, with the key already supplied by your secret manager, run:

```bash
: "${RTSPTOWEB_CONFIG_KEY:?missing configuration key}"
INITIAL="$(cat config.json)" ./rtsptoweb --config site.enc --init-config-env INITIAL --check
INITIAL="$(cat config.json)" ./rtsptoweb --config site.enc --init-config-env INITIAL
```

After startup, verify the streams, restart with the same key and `--config site.enc` alone, and secure or remove plaintext copies under your retention policy. Bootstrap uses an environment variable subject to OS size limits. Use a directory mount for atomic edits. With the key set, existing plaintext files are rejected. With it unset, existing JSON deployments work as before and encrypted files are rejected.

## DVR query compatibility

If DESCRIBE carries a channel query but the recorder advertises a query-free Content-Base and session-level `a=control:*`, try **Keep DVR channel parameters on PLAY** in Advanced or set `rtsp_describe_wildcard` to true for that channel. This keeps the final DESCRIBE target for wildcard aggregate commands. Track SETUP and explicit aggregate URLs still follow the recorder. Leave the option off for standards-compliant devices. Like other boolean channel options, a true channel default applies to all channels.

Use a literal `&` in JSON URLs. The JSON escape `\u0026` decodes to the same character. HTML entities and double escaping change the URL. Editing an archive interval requires updating the channel URL.
