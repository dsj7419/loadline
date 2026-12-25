package tracker_test

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

var links = []link{{name: "junction", to: junctionTo}, {name: "subst drive", to: substDriveOf}}

func junctionTo(t *testing.T, folder, top string) string {
	t.Helper()
	path := filepath.Join(top, "shortcut")
	fspermtest.Junction(t, path, folder)
	return path
}

func substDriveOf(t *testing.T, folder, _ string) string {
	t.Helper()
	return fspermtest.Subst(t, folder)
}
