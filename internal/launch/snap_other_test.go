//go:build !linux

package launch

import (
	"path/filepath"
	"testing"
)

// Only Linux has Snap.
func TestProfileRefusal_NoneWithoutSnap(t *testing.T) {
	folder := t.TempDir()
	before := snapFolders
	t.Cleanup(func() { snapFolders = before })
	snapFolders = []string{filepath.ToSlash(folder)}

	b := Browser{Pref: filepath.ToSlash(filepath.Join(folder, "browser")), AppWindow: true}
	if err := ProfileRefusal(b, filepath.Join(t.TempDir(), "browser")); err != nil {
		t.Errorf("ProfileRefusal(%+v) = %v, want none", b, err)
	}
}
