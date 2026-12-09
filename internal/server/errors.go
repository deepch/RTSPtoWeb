package server

import "errors"

var (
	errNilSource = errors.New("server: nil source")
	errNoCodecs  = errors.New("server: no codecs")
	errNoVideo   = errors.New("server: no video track")
	errNoPackets = errors.New("server: no packets")
	errDuration  = errors.New("server: duration must be positive")
)
