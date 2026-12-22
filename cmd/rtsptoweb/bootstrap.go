package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/deepch/RTSPtoWeb/internal/config"
)

// A persisted configuration always wins, including after dashboard edits.
// Only the variable name is passed on the command line.
func loadOrInitialize(path, variable string, check bool) (*config.Config, []string, error) {
	if variable == "" {
		return config.Load(path)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return config.Load(path)
	}
	if err := config.CheckFileKey(); err != nil {
		return nil, nil, err
	}
	raw := os.Getenv(variable)
	if raw == "" {
		return nil, nil, errors.New("initial configuration variable is empty or missing")
	}
	cfg, warnings, err := config.Parse([]byte(raw))
	if err != nil {
		return nil, nil, errors.New("invalid initial configuration JSON or settings")
	}
	if !check {
		if err := installConfig(path, raw); err != nil {
			return nil, nil, fmt.Errorf("initialize configuration: %w", err)
		}
	}
	return cfg, warnings, nil
}

// Publish a complete, private file without replacing a concurrent writer.
func installConfig(path, raw string) error {
	data, err := config.ProtectFile([]byte(raw))
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".init-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Link(f.Name(), path)
}
