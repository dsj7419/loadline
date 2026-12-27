package tracker_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

var links = []link{{name: "junction", to: linkTo}, {name: "subst drive", to: substDriveOf}}

func substDriveOf(t *testing.T, folder, _ string) string {
	t.Helper()
	return fspermtest.Subst(t, folder)
}
