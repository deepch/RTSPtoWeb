package onvif

import (
	"context"
	"errors"
	"time"

	"github.com/deepch/onvif"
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
	// PTZ profile selection includes all profiles, even beyond the editor limit.
	s, base, err := connect(ctx, c, o, 0)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	addr, ok := s.XAddr(onvif.NamespacePTZ)
	if !ok || !onHost(addr, base) {
		return nil, ErrOffHost
	}
	choices := map[string]string{}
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
		err = s.Stop(ctx, cmd.Profile)
	case "presets":
		choices, err = s.Presets(ctx, cmd.Profile)
	case "goto":
		choices, err = s.GotoPresetWithPresets(ctx, cmd.Profile, cmd.Preset)
	default:
		d := directions[cmd.Action]
		err = s.Move(ctx, cmd.Profile, d[0], d[1], d[2], time.Second)
	}
	return choices, err
}
