# WebRTC playback over HTTP

Use HTTPS in production. The [browser example](../examples/whep.js) waits for local ICE gathering. Supply the same Bearer token on each request when video authorization is enabled. The backend receives protocol `WebRTC`. Management Basic Auth alone does not protect video.

1. Discover the endpoint with HEAD `/stream/{uuid}/channel/{channel}/whep`.
2. POST a receive offer as raw `application/sdp`. A successful response contains a 201 answer and a relative Location. Resolve it against the response URL.
3. Optionally PATCH that session with `application/trickle-ice-sdpfrag`. Expect 204. This implementation accepts client offers and trickle ICE. It does not generate counter-offers or implement ICE restarts. Create a new session after a 422 restart refusal.
4. DELETE the session to release the peer. Disconnects, source removal and connection timeouts also release sessions.

This follows the client-offer flow of [WHEP draft 05](https://datatracker.ietf.org/doc/html/draft-ietf-wish-whep-05). Existing form-based `/webrtc` clients keep their current signaling. Use a single loopback address in `ice_candidates` only for local testing.
