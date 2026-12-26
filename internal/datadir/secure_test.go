package datadir_test

import (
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
