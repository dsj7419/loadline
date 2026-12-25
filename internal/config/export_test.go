package config

import (
	"testing"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

// CheckEdit exposes the check that ends every edit of the accounts, which an
// edit that works never fails.
var CheckEdit = checkEdit

// FinishEdit ends an edit that left data and has to come out as want.
func FinishEdit(t *testing.T, data []byte, want Config, home string) ([]byte, error) {
	t.Helper()

	doc, err := jsonedit.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	return (&accountEdit{doc: doc, cfg: want, home: home}).finish()
}

// SetBeforePublish runs f, for the rest of the test, each time EnsureToken
// has written a new token to its temporary file, at temp, and is about to
// link it into place.
func SetBeforePublish(t *testing.T, f func(temp string)) {
	t.Helper()

	previous := testHookBeforePublish
	testHookBeforePublish = f
	t.Cleanup(func() { testHookBeforePublish = previous })
}

// SetFinalPath replaces fsperm.FinalPath for the rest of the test.
func SetFinalPath(t *testing.T, f func(path string) (string, error)) {
	t.Helper()

	previous := finalPath
	finalPath = f
	t.Cleanup(func() { finalPath = previous })
}
