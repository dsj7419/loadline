package doctor

import (
	"fmt"
	"testing"
)

// AncestorsToCheck and Symlinked expose to the external tests the folders
// the doctor looks for a link in, and its warning of one: a settings file
// the system cannot read, such as a reparse point no filter handles, never
// reaches that warning through Run.
var (
	AncestorsToCheck = ancestorsToCheck
	Symlinked        = symlinked
)

// SetFinalPath replaces, for the rest of the test, how the doctor asks the
// system where a link leads.
func SetFinalPath(t *testing.T, f func(path string) (string, error)) {
	t.Helper()
	previous := finalPath
	finalPath = f
	t.Cleanup(func() { finalPath = previous })
}

var levelNames = [...]string{OK: "ok", Warn: "warn", Fail: "fail"}

// String returns ok, warn or fail, or Level(n) for a value outside them.
func (l Level) String() string {
	if int(l) < len(levelNames) {
		return levelNames[l]
	}
	return fmt.Sprintf("Level(%d)", l)
}

func TestLevel_String(t *testing.T) {
	for level, want := range map[Level]string{OK: "ok", Warn: "warn", Fail: "fail", 7: "Level(7)"} {
		if got := level.String(); got != want {
			t.Errorf("Level(%d).String() = %q, want %q", uint8(level), got, want)
		}
	}
}
