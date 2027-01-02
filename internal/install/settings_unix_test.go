//go:build unix

package install_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/install"
)

// The ingest token must be readable only by the user. Install writes it into
// settings.json, and uninstall backs up the file that holds it, so neither
// may stay readable by group or others, even when the original file was.
func TestApply_KeepsTheTokenPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	original := []byte("{\n  \"model\": \"opus\"\n}\n")
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil { // the mode a default umask gives
		t.Fatal(err)
	}
	o := install.Options{
		Exe:   "/home/u/.local/state/loadline/bin/loadline",
		Port:  8289,
		Token: strings.Repeat("ab", 32),
		Shell: claudeshell.Bash,
	}
	installed, _, _, err := install.Plan(original, o)
	if err != nil {
		t.Fatal(err)
	}
	reverted, _, err := install.Revert(installed, o.Exe, o.Port)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()

	if _, err := install.Apply(t.Context(), readSettings(t, path), installed, now); err != nil {
		t.Fatal(err)
	}
	assertPrivate(t, path)
	backup, err := install.Apply(t.Context(), readSettings(t, path), reverted, now.Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	assertPrivate(t, backup)
	if _, err := install.Apply(t.Context(), readSettings(t, path), installed, now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	assertPrivate(t, path)
}

func assertPrivate(t *testing.T, path string) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("%s holds the ingest token with mode %o, readable by other users", path, perm)
	}
}
