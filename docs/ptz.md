# Camera controls

Set both `http_login` and `http_password` and use HTTPS. Configure the channel's ONVIF service in the camera editor. In a single player, open PTZ controls and select a profile. Hold a direction or zoom button to move. Release it to stop. Preset buttons move to positions stored by the device.

Only management users can POST JSON to `/stream/{uuid}/channel/{channel}/ptz`. Send `X-PTZ: 1` from the same origin. List profiles with `{"action":"profiles"}`, then list presets with `{"action":"presets","profile":"main"}`. Use the returned profile token. The controls send a one-second device timeout with every continuous move. Use cameras that honor this timeout. Preset support varies by profile.

Run `go test ./internal/server -run TestPTZ` to exercise movement, zoom, Stop, presets and authorization against an in-process SOAP camera on loopback.
