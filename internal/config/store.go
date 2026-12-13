package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
)

// rename is os.Rename; tests replace it to reach the fallback.
var rename = os.Rename

// Save writes cfg to path, the same file -config named (issue #398). URLs
// keep their & < > as typed (issues #367, #473). Retired keys of master are
// not written.
//
// Save writes a temporary file next to path and renames it over path, so a
// crash never leaves a half-written config. When that is not possible,
// because the temporary file cannot be created or the rename fails (Docker
// mounts a single file, -v config.json:/config/config.json, and a rename
// over a mount point returns EBUSY or EXDEV), it writes path in place as
// master did and removes the temporary file.
func Save(path string, cfg *Config) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	// Replace the file a symlink points to, not the symlink.
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	tmp, err := writeTemp(path, buf.Bytes(), mode)
	if err == nil {
		err = rename(tmp, path)
		os.Remove(tmp) // no-op after a successful rename
		if err == nil {
			return nil
		}
	}
	if inPlace := writeInPlace(path, buf.Bytes(), mode); inPlace != nil {
		return errors.Join(err, inPlace)
	}
	return nil
}

// writeTemp writes data to a new temporary file in the directory of path
// and returns its name.
func writeTemp(path string, data []byte, mode os.FileMode) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return "", err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(name)
		return "", err
	}
	return name, nil
}

// writeInPlace overwrites path itself, keeping its inode (and a Docker
// bind mount on it).
func writeInPlace(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
