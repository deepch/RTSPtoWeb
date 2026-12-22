package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

func TestSealedBootstrapAndEdits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site.enc")
	t.Setenv("INITIAL", `{"streams":{"gate":{"channels":{"0":{"url":"rtsp://user:example@localhost/demo"}}}}}`)
	const key = "RTSPTOWEB_CONFIG_KEY"
	t.Setenv(key, "")
	if _, _, err := loadOrInitialize(path, "INITIAL", true); err == nil {
		t.Fatal("empty key accepted")
	}
	t.Setenv(key, base64.StdEncoding.EncodeToString(make([]byte, 32)))
	cfg, _, err := loadOrInitialize(path, "INITIAL", false)
	if err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		data, err := os.ReadFile(path)
		if err != nil || bytes.Contains(data, []byte("example")) {
			t.Fatal("unsafe storage")
		}
		if _, _, err := config.Load(path); err != nil {
			t.Fatal(err)
		}
		return data
	}
	read()
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	first := read()
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	second := read()
	if bytes.Equal(first, second) {
		t.Fatal("reused ciphertext")
	}
	second[len(second)-1] ^= 1
	if err := os.WriteFile(path, second, 0600); err != nil {
		t.Fatal(err)
	}
	reject := func() {
		if _, _, err := config.Load(path); err == nil {
			t.Fatal("unexpected success")
		}
	}
	reject()
	if err := os.WriteFile(path, first, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(key, base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32)))
	reject()
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	reject()
}
