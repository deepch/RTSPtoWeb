package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

func loadConfig(args []string, stderr io.Writer) (cfg *config.Config, path string, err error) {
	err = runCLI(context.Background(), args, io.Discard, stderr, func(_ context.Context, c *config.Config, p string) error { cfg, path = c, p; return nil })
	return
}

func TestCLI(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("test.json", []byte(`{"server":{"http_password":"private"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		args, want string
		fail       bool
	}{
		{"--version", version, false}, {"-h", "--config", false}, {"--help", "--check", false},
		{"--check -c test.json", "Configuration valid", false},
		{"-config=test.json --check", "Configuration valid", false},
		{"--config=", "", true}, {"--check", "", true}, {"--unknown", "", true}, {"--config", "", true},
	} {
		t.Run(tt.args, func(t *testing.T) {
			var buf bytes.Buffer
			err := runCLI(context.Background(), strings.Fields(tt.args), &buf, &buf, func(context.Context, *config.Config, string) error { t.Fatal("server started"); return nil })
			if (err != nil) != tt.fail || !strings.Contains(buf.String(), tt.want) || strings.Contains(buf.String(), "private") {
				t.Fatalf("err=%v output=%s", err, buf.String())
			}
		})
	}
}

func TestInitializeConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	args := []string{"--config", "site.json", "--init-config-env", "CONFIG_STRING"}
	t.Setenv("CONFIG_STRING", "private invalid")
	if _, _, err := loadConfig(args, io.Discard); err == nil || strings.Contains(err.Error(), "private") {
		t.Fatalf("validation: %v", err)
	}
	const input = `{"server":{"http_port":":8123"},"streams":{},"extension":42}`
	t.Setenv("CONFIG_STRING", input)
	if _, _, err := loadConfig(append(args, "--check"), io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("site.json"); !os.IsNotExist(err) {
		t.Fatal("check wrote a configuration")
	}
	if _, _, err := loadConfig(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := installConfig("site.json", "{}"); !os.IsExist(err) {
		t.Fatalf("concurrent install: %v", err)
	}
	t.Setenv("CONFIG_STRING", "{}")
	if _, _, err := loadConfig(args, io.Discard); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile("site.json"); err != nil || string(data) != input {
		t.Fatal("initial content changed")
	}
}
