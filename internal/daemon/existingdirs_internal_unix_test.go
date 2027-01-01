//go:build !windows

package daemon

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// The system follows the link in linked/../shared before the "..", so that is
// real/shared, which is not there. Taking the ".." out as text gives the shared
// beside linked, which cannot be looked at.
func TestCheckDir_ARelativeLinkBehindALink(t *testing.T) {
	top := t.TempDir()
	accounts, linked := makeDir(t, top, "real", "accounts"), filepath.Join(top, "linked")
	fspermtest.Symlink(t, filepath.Join(accounts, "b"), "../shared/b")
	fspermtest.LinkFolder(t, linked, accounts)
	fspermtest.LinkAway(t, filepath.Join(top, "shared"))

	if err := checkDir(domain.ConfigDir(filepath.Join(linked, "b"))); foundBy(err) != gone {
		t.Errorf("checkDir = %v, so the dir %s; want %s", err, foundBy(err), gone)
	}
}
