package fileedit_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

func TestReadWhenFree_RefusesALinkToAMissingFile(t *testing.T) {
	link := filepath.Join(t.TempDir(), "settings.json")
	target := filepath.Join(t.TempDir(), "gone.json")
	fspermtest.Symlink(t, link, target)

	_, err := fileedit.ReadWhenFree(t.Context(), link)
	if err == nil {
		t.Fatal("ReadWhenFree read a link that leads nowhere, want a refusal")
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Error("the refusal matches fs.ErrNotExist, which a caller would take for an absent file and replace")
	}
	for _, want := range []string{link, target} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not name %q", err, want)
		}
	}
}

// A command that creates a settings file where there is none goes by this.
func TestReadWhenFree_StillReportsAnAbsentFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "settings.json")

	_, err := fileedit.ReadWhenFree(t.Context(), missing)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadWhenFree = %v, want fs.ErrNotExist", err)
	}
}

// A caller that took the link for an absent file passes a nil original.
func TestApply_RefusesToReplaceALinkToAMissingFile(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "settings.json")
	target := filepath.Join(t.TempDir(), "gone.json")
	fspermtest.Symlink(t, link, target)

	_, err := fileedit.Apply(t.Context(), link, nil, []byte(`{}`), applyTime)
	if err == nil {
		t.Fatal("Apply replaced a link that leads nowhere, want a refusal")
	}
	if errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Apply = %v, want a refusal that does not read as an absent file", err)
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Error("Apply replaced the broken link with a regular file")
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("the link now points to %q (err %v), want %q", got, err, target)
	}
	if got := filetest.Names(t, dir); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("the link's dir holds %q, want only the link; nothing may be written beside it", got)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the link's target stat = %v, want still absent", err)
	}
}
