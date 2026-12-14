# Known issues and deliberate changes

Short entries for the security fixes of stage 8. Stage 11 writes the full
document.

## Revoked tokens work up to `cache_ttl`

The token backend answer is cached for `server.token.cache_ttl` (default
10 s). A token revoked in the backend keeps working until its cache entry
expires. Use `"cache_ttl": "0"` to ask the backend on every request.

## Video routes are not under Basic Auth

As in master, Basic Auth protects the management API and, with `http_auth`,
the UI. Video routes stay open; protect them with the token backend.

## `X-Forwarded-For` is trusted only from `trusted_proxies`

Master took the first `X-Forwarded-For` address from any client, so the ip
sent to the token backend could be forged. Now the headers count only from
`server.trusted_proxies` (default: the local host). Behind a proxy on
another host, list it in `trusted_proxies`, or the token backend sees the
proxy address.

## GET delete and reload refuse cross-site browsers

The GET forms of delete and reload are kept for compatibility, but a
request from a browser page on another site gets `403`. Scripts and tools
that send no `Sec-Fetch-Site`, `Origin` or `Referer` are not affected.

## Camera URL query secrets are masked

Besides `password`, `pass` and `pwd`, the query parameters `passwd`,
`secret` and `token` of a camera URL are shown as `***` in the API. Sending
`***` back in an edit keeps the stored value, only for the same scheme,
user and host.

## At most 16 tracks per channel

The players and `save/mp4` count the first 16 tracks of a source; tracks
from index 16 on are ignored and logged once per channel. Track indexes are
8-bit in the muxers, and a camera announcing more than 127 tracks
overflowed them.
