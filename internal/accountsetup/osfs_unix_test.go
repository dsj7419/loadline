//go:build !windows

package accountsetup

import (
	"path/filepath"
	"testing"
)

// A blank or a dot at the end belongs to the name here.
func TestOSFS_TakesANameThatEndsInABlankOrADotAsItIs(t *testing.T) {
	top := t.TempDir()
	folderAt(t, filepath.Join(top, "acct"))
	for _, name := range []string{"acct ", "acct."} {
		path := filepath.Join(top, name)
		fileAt(t, filepath.Join(path, "own"), "")

		got, err := OSFS{}.Names(path)

		if err != nil || len(got) != 1 || got[0] != "own" {
			t.Errorf("Names(%q) = %q, %v; want its own file", path, got, err)
		}
	}
}
