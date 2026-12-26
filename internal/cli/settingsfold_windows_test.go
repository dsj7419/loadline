package cli

import (
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// linkDir makes link a directory junction to target, as a normal Windows
// account reaches one config folder under a second name. Any user may make a
// junction, so one that cannot be made fails the test, except on a volume
// that can hold none.
func linkDir(t *testing.T, link, target string) {
	t.Helper()
	fspermtest.Junction(t, link, target)
}

// linkFile makes link a symbolic link to the file target. On Windows that
// takes a privilege a developer machine may lack, so the test is skipped
// there, but not in CI (which sets CI=true), whose runners may make them: a
// skip there would pass unseen.
func linkFile(t *testing.T, target, link string) {
	t.Helper()
	err := os.Symlink(target, link)
	switch {
	case err == nil:
	case os.Getenv("CI") == "true":
		t.Fatalf("cannot create symlinks in CI: %v", err)
	default:
		t.Skipf("cannot create symlinks here: %v", err)
	}
}
