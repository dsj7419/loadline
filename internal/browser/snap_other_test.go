//go:build !linux

package browser

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/vartest"
)

// Only Linux has Snap.
func TestProfileRefusal_NoneWithoutSnap(t *testing.T) {
	folder := t.TempDir()
	vartest.Set(t, &snapFolders, []string{filepath.ToSlash(folder)})

	b := Browser{Pref: filepath.ToSlash(filepath.Join(folder, "browser")), AppWindow: true}
	if err := profileRefusal(b, filepath.Join(t.TempDir(), "browser")); err != nil {
		t.Errorf("profileRefusal(%+v) = %v, want none", b, err)
	}
}
