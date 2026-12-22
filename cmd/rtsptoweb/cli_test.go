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
