package config

import (
	"errors"
	"fmt"
	"net/url"
)

// Push is one RTMP server a channel is published to (refactor stage 9).
// The schema and the audio modes are those of RTSPtoRTMP internal/config
// (github.com/deepch/RTSPtoRTMP d279b12), where "audio" belongs to the
// camera; here every target has its own:
//
//	"push": [{"url": "rtmp://a.rtmp.youtube.com/live2/KEY", "audio": "auto"}]
type Push struct {
	// URL is rtmp:// or rtmps:// with the stream key as the last path
	// element. The API masks the key like a camera password.
	URL string `json:"url"`
	// Audio is AudioAuto (empty means auto), AudioCamera, AudioSilent or
	// AudioNone.
	Audio string `json:"audio,omitempty"`
}

// Audio modes: what the RTMP server gets as audio (RTSPtoRTMP).
const (
	// AudioAuto sends the camera's AAC, or silence when the camera has
	// none or another codec. Services like YouTube need an audio track.
	AudioAuto = "auto"
	// AudioCamera sends the camera's AAC, or no audio track.
	AudioCamera = "camera"
	// AudioSilent always sends silence.
	AudioSilent = "silent"
	// AudioNone sends video only.
	AudioNone = "none"
)

// Check validates a push target as RTSPtoRTMP Normalize does. The error
// does not quote the URL: it is answered by the API, and the URL holds the
// stream key.
func (p Push) Check() error {
	var errs []error
	if u, err := url.Parse(p.URL); err != nil || (u.Scheme != "rtmp" && u.Scheme != "rtmps") || u.Host == "" {
		errs = append(errs, errors.New("url is not an rtmp:// or rtmps:// URL"))
	}
	switch p.Audio {
	case "", AudioAuto, AudioCamera, AudioSilent, AudioNone:
	default:
		errs = append(errs, fmt.Errorf("audio %q must be auto, camera, silent or none", p.Audio))
	}
	return errors.Join(errs...)
}
