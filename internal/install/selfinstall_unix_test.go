//go:build unix

package install_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/install"
)

// Unix replaces a binary that is running, so a rename it refuses has some
// other cause, which moving the installed binary aside would not cure. The
// refusal is reported, and the installed binary never leaves its place, not
// even for a moment: hooks run it.
func TestReplaceFile_OnUnixARefusedRenameIsAnError(t *testing.T) {
	dataDir := t.TempDir()
	selfInstall(t, writeBinary(t, "loadline v1"), dataDir)
	target := filepath.Join(dataDir, "bin", binaryName())
	var renamed []string
	install.SetRename(t, func(from, to string) error {
		renamed = append(renamed, filepath.Base(from)+" -> "+filepath.Base(to))
		if len(renamed) == 1 {
			// Without the names os.Rename would give, so that the one in the
			// error comes from SelfInstall.
			return syscall.EACCES
		}
		return os.Rename(from, to)
	})

	_, err := install.SelfInstall(writeBinary(t, "loadline v2"), dataDir)

	if !errors.Is(err, syscall.EACCES) || !strings.Contains(err.Error(), target) {
		t.Errorf("err = %v, want the refusal, naming %s", err, target)
	}
	if len(renamed) != 1 {
		t.Errorf("renames %q, want only the refused one", renamed)
	}
	if content := readFile(t, target); string(content) != "loadline v1" {
		t.Errorf("target holds %q, want the previous binary untouched", content)
	}
	if entries := dirEntries(t, filepath.Dir(target)); !slices.Equal(entries, []string{binaryName()}) {
		t.Errorf("bin dir holds %q, want only the previous binary", entries)
	}
}
