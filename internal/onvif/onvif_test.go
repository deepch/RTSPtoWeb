package onvif

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sdk "github.com/deepch/onvif"

	"github.com/deepch/RTSPtoWeb/internal/onvif/onviftest"
)

const testPassword = "s3cret-pw-7781"

func TestDeviceEndpoint(t *testing.T) {
	good := map[string]string{
		"192.168.1.10":                          "http://192.168.1.10/onvif/device_service",
		" 192.168.1.10:8080":                    "http://192.168.1.10:8080/onvif/device_service",
		"cam.local":                             "http://cam.local/onvif/device_service",
		"fe80::1":                               "http://[fe80::1]/onvif/device_service",
		"https://10.0.0.2/onvif/device_service": "https://10.0.0.2/onvif/device_service",
	}
	for in, want := range good {
		got, err := DeviceEndpoint(in)
		if err != nil || got != want {
			t.Errorf("DeviceEndpoint(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", "  ", "admin:pw@10.0.0.2", "http://admin:pw@10.0.0.2/onvif", "ftp://10.0.0.2", "10.0.0.2/path", "rtsp://10.0.0.2", "http:///x", "10.0.0.2?x"} {
		if _, err := DeviceEndpoint(in); !errors.Is(err, ErrBadHost) {
			t.Errorf("DeviceEndpoint(%q) err = %v, want ErrBadHost", in, err)
		}
	}
}

func TestSameHost(t *testing.T) {
	if !SameHost("10.0.0.2", "HTTP://10.0.0.2/onvif/device_service") {
		t.Error("bare host and its device URL differ")
	}
	if SameHost("10.0.0.2", "10.0.0.3") || SameHost("10.0.0.2", "10.0.0.2:8080") || SameHost("", "") {
		t.Error("different hosts match")
	}
}

func TestProfiles(t *testing.T) {
	cam := onviftest.New(t)
	got, err := Profiles(context.Background(), Credentials{Host: cam.Host(), User: "admin", Password: testPassword}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Token != "main" || got[0].Name != "Main" || got[1].Token != "sub" {
		t.Fatalf("profiles = %+v", got)
	}
	want := "rtsp://" + cam.Host() + "/Streaming/Channels/101?a=1&b=2"
	if got[0].URI != want {
		t.Fatalf("uri = %q, want %q", got[0].URI, want)
	}
	if strings.Contains(cam.Bodies(), testPassword) {
		t.Fatal("the password was sent in clear text over http")
	}
}

func TestProfilesRejectUnrelatedReply(t *testing.T) {
	cam := onviftest.New(t)
	cam.WrongProfilesReply = true
	_, err := Profiles(context.Background(), Credentials{Host: cam.Host()}, Options{})
	if !errors.Is(err, sdk.ErrUnexpectedResponse) {
		t.Fatalf("expected a mismatched SOAP response, got %v", err)
	}
}

func TestProfilesRefused(t *testing.T) {
	cam := onviftest.New(t)
	cam.Refuse = true
	_, err := Profiles(context.Background(), Credentials{Host: cam.Host(), User: "admin", Password: testPassword}, Options{})
	if err == nil {
		t.Fatal("no error")
	}
	if Describe(err) != "camera refused the credentials" {
		t.Fatalf("Describe = %q (err %v)", Describe(err), err)
	}
	if strings.Contains(err.Error(), testPassword) {
		t.Fatalf("password in error: %v", err)
	}
}

func TestProfilesTimeout(t *testing.T) {
	_, err := Profiles(context.Background(), Credentials{Host: "192.0.2.1"}, Options{Timeout: 100 * time.Millisecond})
	if err == nil {
		t.Fatal("no error")
	}
}

func TestPoster(t *testing.T) {
	cam := onviftest.New(t)
	img, err := Poster(context.Background(), Credentials{Host: cam.Host(), User: "admin", Password: testPassword}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(img, onviftest.JPEG) {
		t.Fatalf("image = %x", img)
	}
}

func TestPosterNotJPEG(t *testing.T) {
	cam := onviftest.New(t)
	cam.Image, cam.ImageType = onviftest.PNG, "image/png"
	_, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{})
	if !errors.Is(err, ErrNotJPEG) {
		t.Fatalf("err = %v, want ErrNotJPEG", err)
	}
	cam.Set(func(c *onviftest.Cam) { c.Image, c.ImageType = []byte("<html>no</html>"), "text/html" })
	if _, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{}); err == nil || Describe(err) != ErrNotJPEG.Error() {
		t.Fatalf("html: err = %v, Describe %q", err, Describe(err))
	}
}

func TestPosterSizeLimit(t *testing.T) {
	cam := onviftest.New(t)
	cam.Image = append(append([]byte{}, onviftest.JPEG[:20]...), make([]byte, 64<<10)...)
	_, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{Limit: 16 << 10})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	// Under the limit it passes.
	if _, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{Limit: 128 << 10}); err != nil {
		t.Fatal(err)
	}
}

func TestPosterSnapshotOnOtherHost(t *testing.T) {
	cam := onviftest.New(t)
	other := onviftest.NewOther(t)
	cam.SnapshotURI = other.URL("/snapshot.jpg")
	_, err := Poster(context.Background(), Credentials{Host: cam.Host(), User: "admin", Password: testPassword}, Options{})
	if !errors.Is(err, ErrOffHost) {
		t.Fatalf("err = %v, want ErrOffHost", err)
	}
	if other.Count() != 0 {
		t.Fatal("the other host was fetched")
	}
	for _, uri := range []string{"file:///etc/passwd", "rtsp://127.0.0.1/x", "gopher://127.0.0.1/"} {
		cam.SnapshotURI = uri
		if _, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{}); !errors.Is(err, ErrOffHost) {
			t.Fatalf("%s: err = %v, want ErrOffHost", uri, err)
		}
	}
}

func TestPosterMediaOnOtherHost(t *testing.T) {
	cam := onviftest.New(t)
	other := onviftest.NewOther(t)
	cam.MediaBase = strings.TrimSuffix(other.URL(""), "/")
	_, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{})
	if !errors.Is(err, ErrOffHost) {
		t.Fatalf("err = %v, want ErrOffHost", err)
	}
	if other.Count() != 0 {
		t.Fatal("the other host was called")
	}
}

func TestPosterRedirectToOtherHost(t *testing.T) {
	cam := onviftest.New(t)
	other := onviftest.NewOther(t)
	cam.Redirect = other.URL("/snapshot.jpg")
	if _, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{}); err == nil {
		t.Fatal("redirect to another host was followed")
	}
	if other.Count() != 0 {
		t.Fatal("the other host was fetched")
	}
}

func TestPosterTimeout(t *testing.T) {
	cam := onviftest.New(t)
	cam.Delay = 5 * time.Second
	start := time.Now()
	_, err := Poster(context.Background(), Credentials{Host: cam.Host()}, Options{Timeout: 300 * time.Millisecond})
	if err == nil {
		t.Fatal("no error")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("took %v", time.Since(start))
	}
	if Describe(err) != "camera did not answer in time" {
		t.Fatalf("Describe = %q (err %v)", Describe(err), err)
	}
}

func TestProfilesMediaOnOtherHost(t *testing.T) {
	cam := onviftest.New(t)
	other := onviftest.NewOther(t)
	cam.MediaBase = strings.TrimSuffix(other.URL(""), "/")
	_, err := Profiles(context.Background(), Credentials{Host: cam.Host(), User: "admin", Password: testPassword}, Options{})
	if !errors.Is(err, ErrOffHost) || other.Count() != 0 {
		t.Fatalf("expected refusal before media request, got %v and %d requests", err, other.Count())
	}
}

func TestProfilesOmitForeignStreamURI(t *testing.T) {
	cam := onviftest.New(t)
	cam.StreamHost = "other.invalid"
	list, err := Profiles(context.Background(), Credentials{Host: cam.Host()}, Options{})
	if err != nil || len(list) != 2 || list[0].URI != "" || list[1].URI != "" {
		t.Fatalf("unexpected profiles: %+v, %v", list, err)
	}
}

func TestMediaFallback(t *testing.T) {
	c := onviftest.New(t)
	c.Fallback = true
	cred := Credentials{Host: c.Host()}
	got, err := Profiles(t.Context(), cred, Options{})
	if err != nil || len(got) != 1 || got[0].Token != "legacy" || got[0].URI != "rtsp://"+c.Host()+"/legacy" || c.Count("GetProfiles") != 2 {
		t.Fatalf("fallback profiles %v: %v", got, err)
	}
	img, err := Poster(t.Context(), cred, Options{})
	if err != nil || !bytes.Equal(img, onviftest.JPEG) || c.Count("GetProfiles") != 4 {
		t.Fatalf("fallback poster %x: %v", img, err)
	}
}

func TestProfilesAfterCameraChange(t *testing.T) {
	c, next := onviftest.New(t), onviftest.New(t)
	cred := Credentials{Host: c.Host(), User: "admin", Password: testPassword}
	if _, err := Profiles(t.Context(), cred, Options{}); err != nil {
		t.Fatal(err)
	}
	c.Set(func(c *onviftest.Cam) { c.MediaBase = "http://" + next.Host() })
	next.MainToken = "rotated"
	got, err := Profiles(t.Context(), cred, Options{})
	if err != nil || len(got) != 2 || got[0].Token != "rotated" || !strings.Contains(next.Bodies(), ">rotated<") || strings.Contains(next.Bodies(), ">main<") {
		t.Fatalf("reconnect profiles %v: %v", got, err)
	}
	if _, err := Poster(t.Context(), cred, Options{}); err != nil || next.Count("SnapshotGET") != 1 {
		t.Fatalf("reconnect poster: %v", err)
	}
}

func TestEditorProfileLimit(t *testing.T) {
	cam := onviftest.New(t)
	cam.ExtraProfiles = 15
	cred := Credentials{Host: cam.Host()}
	list, err := Profiles(t.Context(), cred, Options{})
	if err != nil || len(list) != 16 || list[15].Token != "extra13" || cam.Count("GetStreamUri") != 16 {
		t.Fatalf("editor profiles %v, error %v, stream requests %d", list, err, cam.Count("GetStreamUri"))
	}
	choices, err := Control(t.Context(), cred, Options{}, Command{Action: "profiles"})
	if err != nil || len(choices) != 17 || choices["extra14"] != "Extra 14" {
		t.Fatalf("PTZ profiles %v: %v", choices, err)
	}
}

func TestCameraResponseLimits(t *testing.T) {
	c := onviftest.New(t)
	cred := Credentials{Host: c.Host()}
	if _, err := Profiles(t.Context(), cred, Options{Limit: 64}); !errors.Is(err, sdk.ErrResponseTooLarge) || Describe(err) != ErrTooLarge.Error() {
		t.Fatalf("SOAP limit: %v", err)
	}
	const limit = 8192
	c.Set(func(c *onviftest.Cam) { c.Image = append(c.Image, make([]byte, limit-len(c.Image))...) })
	if img, err := Poster(t.Context(), cred, Options{Limit: limit}); err != nil || len(img) != limit {
		t.Fatalf("exact limit: %d bytes, %v", len(img), err)
	}
	if _, err := Poster(t.Context(), cred, Options{Limit: limit - 1}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("one byte over: %v", err)
	}
}

func TestPosterRejectsUserinfo(t *testing.T) {
	c := onviftest.New(t)
	c.SnapshotURI = "http://operator:" + testPassword + "@" + c.Host() + "/snapshot.jpg"
	_, err := Poster(t.Context(), Credentials{Host: c.Host()}, Options{})
	if !errors.Is(err, ErrOffHost) || c.Count("SnapshotGET") != 0 || strings.Contains(Describe(err), testPassword) {
		t.Fatalf("snapshot with credentials: %v", Describe(err))
	}
}
