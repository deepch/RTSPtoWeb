package config

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestONVIFSection(t *testing.T) {
	in := `{"server":{},"streams":{"a":{"channels":{"0":{"url":"rtsp://10.0.0.1/a","onvif":{"host":"10.0.0.1:8080","user":"admin","password":"p&w<d"}}}}}}`
	cfg, warnings, err := Parse([]byte(in))
	if err != nil || len(warnings) != 0 {
		t.Fatalf("err %v, warnings %v", err, warnings)
	}
	o := cfg.Streams["a"].Channels["0"].ONVIF
	if o == nil || o.Host != "10.0.0.1:8080" || o.User != "admin" || o.Password != "p&w<d" {
		t.Fatalf("onvif = %+v", o)
	}
	// The password is saved as is.
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !bytes.Contains(data, []byte(`"password": "p&w<d"`)) {
		t.Fatalf("saved: %s", data)
	}
	again, _, err := Load(path)
	if err != nil || *again.Streams["a"].Channels["0"].ONVIF != *o {
		t.Fatalf("reload: %v %+v", err, again)
	}
	// No onvif key without the section.
	cfg.Streams["a"].Channels["0"] = Channel{URL: "rtsp://10.0.0.1/a"}
	Save(path, cfg)
	data, _ = os.ReadFile(path)
	if bytes.Contains(data, []byte("onvif")) {
		t.Fatalf("saved: %s", data)
	}
}

func TestONVIFHostChecked(t *testing.T) {
	for host, good := range map[string]bool{
		"10.0.0.1":                   true,
		"cam.local:8000":             true,
		"https://10.0.0.1/onvif/x":   true,
		"":                           false,
		"admin:pw@10.0.0.1":          false,
		"http://admin:pw@10.0.0.1/x": false,
		"10.0.0.1/onvif":             false,
		"ftp://10.0.0.1":             false,
		"10.0.0.1 10.0.0.2":          false,
	} {
		_, _, err := Parse([]byte(`{"streams":{"a":{"channels":{"0":{"url":"rtsp://x/a","onvif":{"host":"` + host + `"}}}}}}`))
		if (err == nil) != good {
			t.Errorf("host %q: err %v", host, err)
		}
		if err != nil && !strings.Contains(err.Error(), "onvif host") {
			t.Errorf("host %q: %v", host, err)
		}
	}
}
