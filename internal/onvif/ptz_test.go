package onvif

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/onvif/onviftest"
	sdk "github.com/deepch/onvif"
)

func TestStopAfterTimedOutMove(t *testing.T) {
	c := onviftest.New(t)
	c.MoveDelay = 2 * time.Second
	cred := Credentials{Host: c.Host()}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	_, err := Control(ctx, cred, Options{}, Command{Action: "left", Profile: "main"})
	if !errors.Is(err, context.DeadlineExceeded) || c.Count("ContinuousMove") != 1 || !strings.Contains(c.Bodies(), ">PT1S<") {
		t.Fatalf("move timeout: %v", err)
	}
	if _, err := Control(t.Context(), cred, Options{}, Command{Action: "stop", Profile: "main"}); err != nil || c.Count("Stop") != 1 {
		t.Fatalf("stop: %v", err)
	}
}

func TestPTZRejectsForeignService(t *testing.T) {
	c, other := onviftest.New(t), onviftest.NewOther(t)
	c.PTZBase = other.URL("")
	_, err := Control(t.Context(), Credentials{Host: c.Host(), User: "admin", Password: testPassword}, Options{}, Command{Action: "left", Profile: "main"})
	if !errors.Is(err, ErrOffHost) || other.Count() != 0 {
		t.Fatalf("foreign service received %d calls: %v", other.Count(), err)
	}
}

func TestPresetChoicesAndMembership(t *testing.T) {
	c := onviftest.New(t)
	cred := Credentials{Host: c.Host()}
	for _, action := range []string{"presets", "goto"} {
		choices, err := Control(t.Context(), cred, Options{}, Command{Action: action, Profile: "main", Preset: "1"})
		if err != nil || choices["1"] != "Home" {
			t.Fatalf("%s: %v, %v", action, choices, err)
		}
	}
	_, err := Control(t.Context(), cred, Options{}, Command{Action: "goto", Profile: "main", Preset: "missing"})
	if !errors.Is(err, sdk.ErrUnknownPreset) || c.Count("GotoPreset") != 1 {
		t.Fatalf("unknown preset: %v, commands %d", err, c.Count("GotoPreset"))
	}
}
