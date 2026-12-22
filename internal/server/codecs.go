package server

import (
	"reflect"

	"github.com/deepch/vdk/av"
)

// sameCodecs reports whether a and b describe the same tracks: the same
// types in the same order with the same parameters (SPS/PPS, VPS, audio
// config). A camera that reconnects with the same SPS/PPS gets a new relay
// generation but the same codecs, and its viewers can go on.
//
// vdk CodecData values are plain structs of the parsed parameters and
// their raw bytes, so they are compared by value.
func sameCodecs(a, b []av.CodecData) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == nil || b[i] == nil {
			if a[i] != nil || b[i] != nil {
				return false
			}
			continue
		}
		if a[i].Type() != b[i].Type() || !reflect.DeepEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}
