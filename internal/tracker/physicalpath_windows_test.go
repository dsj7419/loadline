package tracker_test

import (
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

var links = []link{{name: "junction", to: junctionTo}, {name: "subst drive", to: substDriveOf}}

func junctionTo(t *testing.T, folder, top string) string {
	t.Helper()
	path := filepath.Join(top, "shortcut")
	//nolint:gosec // G204: the paths are the test's own temporary folders
	if out, err := exec.CommandContext(t.Context(), "cmd", "/c", "mklink", "/J", path, folder).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v %s", err, out)
	}
	return path
}

func substDriveOf(t *testing.T, folder, _ string) string {
	t.Helper()
	return fspermtest.Subst(t, folder)
}
