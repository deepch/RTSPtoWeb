package server

import "errors"

// Errors shared by the players of package server (WebRTC, HLS, MSE). A
// silent source is relay.ErrNoPackets of vdk.

// ErrCodecsChanged means the camera now sends a different set of tracks;
// the player has to start again with the new codecs.
var ErrCodecsChanged = errors.New("stream codecs changed")
