//go:build integration

package server

import (
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/deepch/RTSPtoWeb/internal/onvif"
	"github.com/deepch/RTSPtoWeb/internal/onvif/onviftest"
)

// TestDiscoveryUI runs test/ui/discovery.cjs with Playwright and loopback SOAP.
func TestDiscoveryUI(t *testing.T) {
	c := onviftest.New(t)
	c.TokenPaths = true
	e := newEnv(t, onvifConfig(c.Host(), `"http_demo":true,"http_login":"u","http_password":"p"`), func(o *Options) {
		o.ONVIF.Discover = func(ctx context.Context) ([]onvif.Camera, error) {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(500 * time.Millisecond):
				return []onvif.Camera{{Address: "127.0.0.1", Name: "Test patterns", Model: "Loopback PTZ", XAddr: "http://" + c.Host() + "/onvif/device_service"}}, nil
			}
		}
	})
	ts := httptest.NewServer(e.srv)
	defer ts.Close()
	cmd := exec.CommandContext(t.Context(), "node", "../../test/ui/discovery.cjs")
	cmd.Env = append(os.Environ(), "BASE_URL="+ts.URL, "MOCK_TRANSPORT=loopback", "HTTP_LOGIN=u", "HTTP_PASSWORD=p")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if c.Count("GetStreamUri") != 4 {
		t.Fatalf("stream requests: %d", c.Count("GetStreamUri"))
	}
}
