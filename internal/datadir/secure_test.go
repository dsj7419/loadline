package datadir_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/datadir"
)

// SecureIfPresent leaves a data directory that is plainly missing for whoever
// creates it next: it secures nothing, makes nothing and reports no note.
func TestSecureIfPresent_LeavesAMissingDirectoryAlone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-there")

	note, err := datadir.SecureIfPresent(dir, filepath.Dir(dir))
	if err != nil {
		t.Fatalf("SecureIfPresent = %v, want nil", err)
	}
	if note != "" {
		t.Errorf("SecureIfPresent note = %q, want none", note)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("SecureIfPresent made %s; want it left alone", dir)
	}
}

func TestSecureLetsRead_HelpsAgainstARefusalAlone(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "config.json")
	_, err := os.ReadFile(missing)
	for _, err := range []error{nil, err} {
		if datadir.SecureLetsRead(missing, err) {
			t.Errorf("SecureLetsRead of %v = true, want false", err)
		}
	}
}

// assertSecureLetsRead checks that the user is kept from path, a file in a data
// directory, that SecureLetsRead says want of it, and that Secure then does as
// it says.
func assertSecureLetsRead(t *testing.T, path string, want bool) {
	t.Helper()
	_, err := os.ReadFile(path)
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("read %s: %v, want the user kept out; the test proves nothing", path, err)
	}

	says := datadir.SecureLetsRead(path, err)

	dir := filepath.Dir(path)
	if err := secured(dir, filepath.Dir(dir)); err != nil {
		t.Fatalf("Secure: %v", err)
	}
	_, err = os.ReadFile(path)
	if lets := err == nil; says != want || lets != want {
		t.Errorf("SecureLetsRead = %t, and after Secure reading gives %v; want %t of both", says, err, want)
	}
}
