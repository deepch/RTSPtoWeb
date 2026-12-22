# API notes

Short notes on security behaviour of the API. The full API reference is
written in stage 11; until then see `docs/api.md` of master.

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
