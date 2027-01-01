package datadir

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

func TestMake_TakesADataDirectoryWhoseBrowserProfileIsBeingDeleted(t *testing.T) {
	profileGoingAway(t, func(t *testing.T, profile string) {
		t.Helper()
		time.AfterFunc(20*time.Millisecond, fspermtest.DeletePending(t, profile))
	})
}

// A cloud service would copy the dashboard's cookie, and then the token, to the
// cloud.
func TestPrepareBrowserProfile_RefusesADataDirectoryInASyncRoot(t *testing.T) {
	root := syncedFolder(t)
	dir := filepath.Join(root, "loadline")

	err := PrepareBrowserProfile(filepath.Join(dir, browserProfile))

	assertSynced(t, "PrepareBrowserProfile", errorText(err), dir, root)
	if _, statErr := os.Lstat(dir); !errors.Is(statErr, fs.ErrNotExist) {
		t.Errorf("PrepareBrowserProfile made %s (%v), in a sync root, although it refused it", dir, statErr)
	}
}
