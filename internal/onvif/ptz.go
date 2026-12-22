package onvif

import (
	"context"
	"errors"
	"time"

	"github.com/deepch/onvif"
	"github.com/deepch/onvif/schema"
	"github.com/deepch/onvif/svc/ptz"
)

type Command struct {
	Action  string `json:"action"`
	Profile string `json:"profile"`
	Preset  string `json:"preset"`
}

var directions = map[string][3]float64{"left": {-.5, 0, 0}, "right": {.5, 0, 0}, "up": {0, .5, 0}, "down": {0, -.5, 0}, "in": {0, 0, .5}, "out": {0, 0, -.5}}

func (cmd Command) Valid() bool {
	if cmd.Action == "profiles" {
		return true
	}
	_, move := directions[cmd.Action]
	return cmd.Profile != "" && len(cmd.Profile) <= 128 && (move || cmd.Action == "stop" || cmd.Action == "presets" || cmd.Action == "goto" && cmd.Preset != "" && len(cmd.Preset) <= 128)
}

// Control only addresses a service advertised by the configured camera.
func Control(ctx context.Context, c Credentials, o Options, cmd Command) (map[string]string, error) {
	if !cmd.Valid() {
		return nil, errors.New("invalid PTZ command")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	s, base, err := connect(ctx, c, o)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	addr, ok := s.XAddr(onvif.NamespacePTZ)
	if !ok || !onHost(addr, base) {
		return nil, ErrOffHost
	}
	choices := map[string]string{}
	profile := schema.ReferenceToken(cmd.Profile)
	switch cmd.Action {
	case "profiles":
		profiles, err := mediaProfiles(ctx, s, base)
		if err != nil {
			return nil, err
		}
		for _, p := range profiles {
			choices[p.Token] = p.Name
		}
	case "stop":
		_, err = ptz.Stop(ctx, s, ptz.StopRequest{ProfileToken: profile})
	case "presets", "goto":
		list, e := ptz.GetPresets(ctx, s, ptz.GetPresetsRequest{ProfileToken: profile})
		if e != nil {
			return nil, e
		}
		for _, p := range list.Preset {
			if p.Token == nil {
				continue
			}
			name := string(*p.Token)
			if p.Name != nil {
				name = string(*p.Name)
			}
			choices[string(*p.Token)] = name
		}
		if cmd.Action == "goto" {
			if _, ok := choices[cmd.Preset]; !ok {
				return nil, errors.New("unknown preset")
			}
			_, err = ptz.GotoPreset(ctx, s, ptz.GotoPresetRequest{ProfileToken: profile, PresetToken: schema.ReferenceToken(cmd.Preset)})
		}
	default:
		d := directions[cmd.Action]
		velocity := schema.PTZSpeed{}
		if d[2] != 0 {
			velocity.Zoom = &schema.Vector1D{X: d[2]}
		} else {
			velocity.PanTilt = &schema.Vector2D{X: &d[0], Y: &d[1]}
		}
		timeout := "PT1S"
		_, err = ptz.ContinuousMove(ctx, s, ptz.ContinuousMoveRequest{ProfileToken: profile, Velocity: velocity, Timeout: &timeout})
	}
	return choices, err
}
