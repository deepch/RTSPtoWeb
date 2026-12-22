# Dashboard

Configure both `http_login` and `http_password`, then open Dashboard from the navigation rail. The page reads `GET /dashboard` every three seconds. Management credentials are required even if UI pages are public.

```sh
curl -u admin https://example.org/dashboard
```

Source rates use received video access units and payload bytes in sampling windows of at least one second. Viewers are relay subscribers, so shared HLS packaging counts once and push or recording clients can also subscribe. The server totals use the same definition. Uptime counts seconds since server startup or the last successful camera connection. The error counter records source failures and collapses matching reports within one second. A successful connection after an error increments reconnects. Channel replacement resets the counters.

Dial time measures the last successful source connection. Packet age measures time since local receipt. Neither measures glass-to-glass latency. Idle on-demand channels stay asleep.
