//go:build !windows

package cli_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// lockOutOfAll keeps the user out of the data directory, and so out of all it
// holds.
func lockOutOfAll(t *testing.T, paths config.Paths) {
	t.Helper()
	fspermtest.LockOut(t, paths.DataDir)
}
