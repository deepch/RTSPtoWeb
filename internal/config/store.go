package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// rename and chmod are the os calls; tests replace them to reach the
// fallback and to check that it does not change the mode.
var (
	rename = os.Rename
	chmod  = (*os.File).Chmod
)

// Save writes cfg to path, the same file -config named (issue #398). URLs
// keep their & < > as typed (issues #367, #473). Retired keys of master are
// not written.
//
// Save writes a temporary file next to path and renames it over path, so a
// crash never leaves a half-written config. Only when that cannot work does
// it write path in place, as master did, and remove the temporary file:
// the rename fails with EBUSY or EXDEV (Docker mounts a single file,
// -v config.json:/config/config.json), or the directory does not allow a
// new file (EACCES, EROFS). Any other error, such as ENOSPC or a failed
// write of the temporary file, is returned and path is left untouched.
func Save(path string, cfg *Config) error {
	return saveJSON(path, cfg, true)
}

// SaveAtomic refuses in-place writes when the filesystem cannot replace the file.
func SaveAtomic(path string, doc map[string]json.RawMessage) error {
	return saveJSON(path, doc, false)
}

func saveJSON(path string, cfg any, allowInPlace bool) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(cfg); err != nil {
		return err
	}
	data, err := ProtectFile(buf.Bytes())
	if err != nil {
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
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		if allowInPlace && (errors.Is(err, syscall.EACCES) || errors.Is(err, syscall.EROFS)) {
			return inPlace(err, path, data, mode)
		}
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if err := chmod(tmp, mode); err != nil {
		tmp.Close()
		return err
	}
	if err := writeFile(tmp, data); err != nil {
		return err
	}
	if err := rename(tmp.Name(), path); err != nil {
		if allowInPlace && (errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EXDEV)) {
			return inPlace(err, path, data, mode)
		}
		return err
	}
	return nil
}

// inPlace overwrites path itself, keeping its inode (and a Docker bind
// mount on it). cause is the error that made the atomic way fail. It does
// not chmod: an existing file keeps its mode, OpenFile gives a new one
// mode, and a chmod of a file owned by another user (a Docker mount) would
// fail with EPERM after the data is already written.
func inPlace(cause error, path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return errors.Join(cause, err)
	}
	if err := writeFile(f, data); err != nil {
		return errors.Join(cause, err)
	}
	return nil
}

// writeFile writes data, syncs and closes f.
func writeFile(f *os.File, data []byte) error {
	_, err := f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
