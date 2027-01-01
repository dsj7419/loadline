package accountcmd

import (
	"context"
	"testing"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/vartest"
)

// SetAccountSteps has accounts add and remove take their steps with take, for
// the rest of the test.
func SetAccountSteps(t *testing.T, take func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error)) {
	t.Helper()
	vartest.Set(t, &takeAccountSteps, take)
}

// The functions below are for a process that plays a loadline. It ends with
// its part, so what they set stays set.

// LosePhysicalWorkDir makes loadline start fail with err to find the path of
// its folder without links.
func LosePhysicalWorkDir(err error) {
	physicalWorkDir = func() (string, error) { return "", err }
}

// SetWorkDirs makes loadline start find physical as the path of its folder
// without links, and typed as the one the user went there by.
func SetWorkDirs(physical, typed string) {
	physicalWorkDir = func() (string, error) { return physical, nil }
	typedWorkDir = func() (string, error) { return typed, nil }
}

// BeforePhysicalWorkDir makes loadline start call f before it looks for the
// path of its folder without links.
func BeforePhysicalWorkDir(f func()) {
	previous := physicalWorkDir
	physicalWorkDir = func() (string, error) {
		f()
		return previous()
	}
}

// LoseTypedWorkDir makes loadline start fail with err to find the path the
// user went to its folder by.
func LoseTypedWorkDir(err error) {
	typedWorkDir = func() (string, error) { return "", err }
}
