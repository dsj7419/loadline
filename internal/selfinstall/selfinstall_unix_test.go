//go:build unix

package selfinstall_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// To replace the binary takes rights on bin, not on the binary.
func TestSelfInstall_ReplacesAnIdenticalBinaryThatTheUserCannotUse(t *testing.T) {
	for name, mode := range map[string]fs.FileMode{"it cannot be run": 0o600, "it cannot be read": 0o100} {
		t.Run(name, func(t *testing.T) {
			if os.Geteuid() == 0 && mode == 0o100 {
				skiptest.OutsideCI(t, "no mode keeps root out")
			}
			dataDir := t.TempDir()
			src := writeBinary(t, "loadline v1")
			target := filepath.Join(dataDir, "bin", binaryName())
			selfInstall(t, src, dataDir)
			if err := os.Chmod(target, mode); err != nil {
				t.Fatal(err)
			}

			if got, err := selfinstall.Plan(src, dataDir); got != selfinstall.Replace || err != nil {
				t.Errorf("Plan = %d, %v; want Replace (%d)", got, err, selfinstall.Replace)
			}

			selfInstall(t, src, dataDir)

			info, err := os.Stat(target)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != 0o700 {
				t.Errorf("installed binary has mode %#o, want 0700", got)
			}
		})
	}
}

// It may be this very version, so nothing says that it is another.
func TestAnotherInstalled_FailsForAProgramThatTheUserMayNotRead(t *testing.T) {
	dataDir := t.TempDir()
	selfInstall(t, exetest.Path(t), dataDir)
	fspermtest.Unreadable(t, filepath.Join(dataDir, "bin", binaryName()))

	if another, err := selfinstall.AnotherInstalled(dataDir); another || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("AnotherInstalled = %t, %v; want false and the refusal", another, err)
	}
	if replaces, err := selfinstall.ReplacesInstalled(dataDir); !replaces || !errors.Is(err, fs.ErrPermission) {
		t.Errorf("ReplacesInstalled = %t, %v; want true and the refusal", replaces, err)
	}
}

func TestReplaceFile_OnUnixARefusedRenameIsAnError(t *testing.T) {
	dataDir := t.TempDir()
	selfInstall(t, writeBinary(t, "loadline v1"), dataDir)
	target := filepath.Join(dataDir, "bin", binaryName())
	var renamed []string
	selfinstall.SetRename(t, func(from, to string) error {
		renamed = append(renamed, filepath.Base(from)+" -> "+filepath.Base(to))
		if len(renamed) == 1 {
			// Without the names os.Rename would give, so that the one in the
			// error comes from Install.
			return syscall.EACCES
		}
		return os.Rename(from, to)
	})

	_, err := selfinstall.Install(writeBinary(t, "loadline v2"), dataDir)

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
