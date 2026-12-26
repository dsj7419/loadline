package cli

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// Two config dirs that reach one settings file edit it once. settingsFiles
// compares where each settings.json resolves to after every link is followed,
// so a folder reached under a second name, and a settings.json that is itself
// a link to another account's file, share one entry, named as the first of
// them reached it.
func TestSettingsFiles_FoldsConfigDirsThatReachOneFile(t *testing.T) {
	t.Run("a folder reached under a second name", func(t *testing.T) {
		root := t.TempDir()
		realDir := filepath.Join(root, "real")
		if err := os.MkdirAll(realDir, 0o700); err != nil {
			t.Fatal(err)
		}
		second := filepath.Join(root, "second")
		fspermtest.LinkFolder(t, second, realDir)

		got, err := settingsFiles([]string{realDir, second})
		if err != nil {
			t.Fatalf("settingsFiles: %v", err)
		}
		if want := []string{filepath.Join(realDir, "settings.json")}; !slices.Equal(got, want) {
			t.Errorf("settingsFiles = %q, want %q", got, want)
		}
	})

	t.Run("a settings.json that links to another account's file", func(t *testing.T) {
		account := t.TempDir()
		accountSettings := filepath.Join(account, "settings.json")
		if err := os.WriteFile(accountSettings, []byte(`{"model": "opus"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		other := t.TempDir()
		fspermtest.Symlink(t, filepath.Join(other, "settings.json"), accountSettings)

		got, err := settingsFiles([]string{account, other})
		if err != nil {
			t.Fatalf("settingsFiles: %v", err)
		}
		if want := []string{accountSettings}; !slices.Equal(got, want) {
			t.Errorf("settingsFiles = %q, want %q", got, want)
		}
	})
}

// Hard-linked settings files are two files, not one reached twice: a rename
// replaces one of the two names, and the other keeps its own data, so each is
// edited. They are not folded.
func TestSettingsFiles_KeepsHardLinkedFilesApart(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	aSettings := filepath.Join(a, "settings.json")
	if err := os.WriteFile(aSettings, []byte(`{"model": "opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bSettings := filepath.Join(b, "settings.json")
	switch err := os.Link(aSettings, bSettings); {
	case err == nil:
	case os.Getenv("CI") == "true":
		t.Fatalf("cannot create hard links in CI: %v", err)
	default:
		t.Skipf("cannot create hard links here: %v", err)
	}

	got, err := settingsFiles([]string{a, b})
	if err != nil {
		t.Fatalf("settingsFiles: %v", err)
	}
	if want := []string{aSettings, bSettings}; !slices.Equal(got, want) {
		t.Errorf("settingsFiles = %q, want %q", got, want)
	}
}
