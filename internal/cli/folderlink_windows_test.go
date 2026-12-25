package cli_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// linkFolder makes link a junction to target.
func linkFolder(t *testing.T, link, target string) {
	t.Helper()
	fspermtest.Junction(t, link, target)
}
