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

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/install"
)

// On Unix a copy that has lost its execute bit cannot be run, so install
// treats it as different even when its bytes match: PlanSelfInstall reports the
// replacement, and SelfInstall puts an executable binary back.
func TestSelfInstall_ReplacesANonExecutableBinary(t *testing.T) {
	dataDir := t.TempDir()
	src := writeBinary(t, "loadline v1")
	target := filepath.Join(dataDir, "bin", binaryName())
	selfInstall(t, src, dataDir)
	if err := os.Chmod(target, 0o600); err != nil {
		t.Fatal(err)
	}

	changes, err := install.PlanSelfInstall(src, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	if !install.HasEdits(changes) {
		t.Errorf("PlanSelfInstall = %+v, want a replacement of the non-executable binary", changes)
	}

	selfInstall(t, src, dataDir)

	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o100 == 0 {
		t.Errorf("installed binary has mode %o, want it executable again", info.Mode().Perm())
	}
}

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
	if content := filetest.Read(t, target); string(content) != "loadline v1" {
		t.Errorf("target holds %q, want the previous binary untouched", content)
	}
	if entries := filetest.Names(t, filepath.Dir(target)); !slices.Equal(entries, []string{binaryName()}) {
		t.Errorf("bin dir holds %q, want only the previous binary", entries)
	}
}
