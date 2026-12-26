package jsonedit_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

// A settings file that is a link to a file that is gone is not an absent file:
// reading it as one would let the write put a plain file where the link was,
// dropping the link. ReadWhenFree refuses instead, and the refusal names the
// link and where it leads.
func TestReadWhenFree_RefusesALinkToAMissingFile(t *testing.T) {
	link := filepath.Join(t.TempDir(), "settings.json")
	target := filepath.Join(t.TempDir(), "gone.json")
	symlink(t, target, link)

	_, err := jsonedit.ReadWhenFree(t.Context(), link)
	if !errors.Is(err, jsonedit.ErrBrokenLink) {
		t.Fatalf("ReadWhenFree = %v, want ErrBrokenLink", err)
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

// The target may be brought back in the moment between the two looks. A read
// that finds it then proceeds, rather than refusing a link that now leads
// somewhere.
func TestReadWhenFree_ReadsALinkWhoseTargetAppears(t *testing.T) {
	link := filepath.Join(t.TempDir(), "settings.json")
	target := filepath.Join(t.TempDir(), "settings.json")
	symlink(t, target, link)
	jsonedit.SetAfterBrokenLink(t, func() { writeFile(t, target, []byte(`{"model": "opus"}`)) })

	data, err := jsonedit.ReadWhenFree(t.Context(), link)
	if err != nil {
		t.Fatalf("ReadWhenFree = %v, want the target that appeared", err)
	}
	if string(data) != `{"model": "opus"}` {
		t.Errorf("ReadWhenFree read %s, want the target that appeared", data)
	}
}

// A plain missing file, with no link in its place, is still reported as absent,
// so a command that creates a settings file where none is goes on.
func TestReadWhenFree_StillReportsAnAbsentFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "settings.json")

	_, err := jsonedit.ReadWhenFree(t.Context(), missing)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ReadWhenFree = %v, want fs.ErrNotExist", err)
	}
	if errors.Is(err, jsonedit.ErrBrokenLink) {
		t.Error("an absent file was refused as a broken link")
	}
}

// Apply inherits the refusal: a caller that passes a nil original, as one that
// saw not-found would, is still refused, and the link is left as it is with
// nothing written beside it.
func TestApply_RefusesToReplaceALinkToAMissingFile(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "settings.json")
	target := filepath.Join(t.TempDir(), "gone.json")
	symlink(t, target, link)

	if _, err := jsonedit.Apply(t.Context(), link, nil, []byte(`{}`), applyTime); !errors.Is(err, jsonedit.ErrBrokenLink) {
		t.Fatalf("Apply = %v, want ErrBrokenLink", err)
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
	if got := dirEntries(t, dir); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("the link's dir holds %q, want only the link; nothing may be written beside it", got)
	}
	if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the link's target stat = %v, want still absent", err)
	}
}
