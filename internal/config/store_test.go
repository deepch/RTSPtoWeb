package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// A URL with ? and & is saved as typed and read back whole (#473, #367).
func TestSaveKeepsQueryURL(t *testing.T) {
	const u = "rtsp://user:pass@10.0.0.5/cam/realmonitor?channel=7&subtype=0&a=<b>"
	cfg := &Config{Streams: map[string]Stream{"dvr": {Name: "DVR", Channels: map[string]Channel{"0": {URL: u}}}}}
	if err := cfg.Normalize(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), u) || strings.Contains(string(data), `\u00`) {
		t.Fatalf("saved file:\n%s", data)
	}
	got, warnings, err := Load(path)
	if err != nil || len(warnings) != 0 {
		t.Fatal(err, warnings)
	}
	if got.Streams["dvr"].Channels["0"].URL != u || !reflect.DeepEqual(got, cfg) {
		t.Fatalf("reloaded = %+v", got)
	}
}

// Saving a master config drops the retired keys and keeps the rest.
func TestSaveMasterConfig(t *testing.T) {
	cfg, _, err := Load("testdata/master-config.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	for _, key := range []string{"rtsp_port", "http_dir", "http_debug", `"debug":`, `"defaults"`} {
		if strings.Contains(string(data), key) {
			t.Errorf("%s still in saved file:\n%s", key, data)
		}
	}
	again, warnings, err := Load(path)
	if err != nil || len(warnings) != 0 || !reflect.DeepEqual(cfg, again) {
		t.Fatalf("reload: %v %v\n%+v\n%+v", err, warnings, cfg, again)
	}
	if !strings.Contains(string(data), `"audio": true`) {
		t.Errorf("audio lost:\n%s", data)
	}
}

// Save writes the file it is given, not config.json in the working
// directory (#398), keeps its mode, follows a symlink and leaves no
// temporary files.
func TestSaveWritesGivenPath(t *testing.T) {
	work, etc := t.TempDir(), t.TempDir()
	t.Chdir(work)
	path := filepath.Join(etc, "rtsptoweb.json")
	os.WriteFile(path, []byte(`{}`), 0o600)
	link := filepath.Join(etc, "link.json")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{Server: Server{HTTPPort: ":9000"}}
	if err := Save(link, cfg); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink replaced: %v %v", fi, err)
	}
	got, _, err := Load(path)
	if err != nil || got.Server.HTTPPort != ":9000" {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", fi.Mode())
	}
	if entries, _ := os.ReadDir(work); len(entries) != 0 {
		t.Errorf("wrote into the working directory: %v", entries)
	}
	if entries, _ := os.ReadDir(etc); len(entries) != 2 {
		t.Errorf("leftover files: %v", entries)
	}
}

func TestSaveFailsWithoutDir(t *testing.T) {
	if err := Save(filepath.Join(t.TempDir(), "no", "config.json"), &Config{}); err == nil {
		t.Fatal("no error")
	}
}

// When the rename fails (a single file mounted by Docker gives EBUSY or
// EXDEV), Save writes the file in place, keeps its inode and leaves no
// temporary file.
func TestSaveInPlaceWhenRenameFails(t *testing.T) {
	orig := rename
	t.Cleanup(func() { rename = orig })
	rename = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EBUSY} }

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	os.WriteFile(path, []byte(`{"server": {"http_port": ":1"}, "padding": "`+strings.Repeat("x", 4096)+`"}`), 0o600)
	before, _ := os.Stat(path)
	const u = "rtsp://h/p?a=1&b=2"
	cfg := &Config{Server: Server{HTTPPort: ":9000"}, Streams: map[string]Stream{"s": {Channels: map[string]Channel{"0": {URL: u}}}}}
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	got, warnings, err := Load(path)
	if err != nil || len(warnings) != 0 || got.Server.HTTPPort != ":9000" || got.Streams["s"].Channels["0"].URL != u {
		t.Fatalf("Load = %+v, %v, %v", got, warnings, err)
	}
	after, _ := os.Stat(path)
	if !os.SameFile(before, after) {
		t.Error("file replaced, want written in place")
	}
	if after.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", after.Mode())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("leftover files: %v", entries)
	}
}

// Any other rename error is returned and the config is left as it was.
func TestSaveKeepsFileOnOtherErrors(t *testing.T) {
	orig := rename
	t.Cleanup(func() { rename = orig })
	rename = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.ENOSPC} }

	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	old := []byte(`{"server": {"http_port": ":1"}}`)
	os.WriteFile(path, old, 0o600)
	if err := Save(path, &Config{Server: Server{HTTPPort: ":9000"}}); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("Save = %v, want ENOSPC", err)
	}
	if data, _ := os.ReadFile(path); !bytes.Equal(data, old) {
		t.Errorf("config changed: %s", data)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Errorf("leftover files: %v", entries)
	}
}

// A directory without write permission (EACCES on the temporary file)
// still lets Save update the writable config file in place.
func TestSaveInPlaceWhenDirReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions and a non-root user")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	os.WriteFile(path, []byte(`{}`), 0o600)
	os.Chmod(dir, 0o500)
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := Save(path, &Config{Server: Server{HTTPPort: ":9000"}}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := Load(path); err != nil || got.Server.HTTPPort != ":9000" {
		t.Fatalf("Load = %+v, %v", got, err)
	}
}

// The in-place write never chmods: on a file owned by another user (a
// Docker mount) chmod fails with EPERM after the data is written.
func TestSaveInPlaceDoesNotChmod(t *testing.T) {
	origRename, origChmod := rename, chmod
	t.Cleanup(func() { rename, chmod = origRename, origChmod })
	rename = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
	chmod = func(f *os.File, mode os.FileMode) error {
		if filepath.Base(f.Name()) == "config.json" {
			return &os.PathError{Op: "chmod", Path: f.Name(), Err: syscall.EPERM}
		}
		return origChmod(f, mode)
	}

	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{}`), 0o640)
	if err := Save(path, &Config{Server: Server{HTTPPort: ":9000"}}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := Load(path); err != nil || got.Server.HTTPPort != ":9000" {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if fi, _ := os.Stat(path); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v", fi.Mode())
	}
}

func TestSaveAtomicRefusesBindMountFallback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	old := rename
	defer func() { rename = old }()
	rename = func(string, string) error { return syscall.EBUSY }
	if err := SaveAtomic(path, nil); !errors.Is(err, syscall.EBUSY) {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "{}" {
		t.Fatal("original file changed")
	}
}
