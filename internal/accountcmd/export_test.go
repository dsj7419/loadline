package accountcmd

import (
	"context"
	"testing"

	"github.com/dsj7419/loadline/internal/accountsetup"
)

// SetAccountSteps has accounts add and remove take their steps with take, for
// the rest of the test.
func SetAccountSteps(t *testing.T, take func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error)) {
	t.Helper()

	previous := takeAccountSteps
	takeAccountSteps = take
	t.Cleanup(func() { takeAccountSteps = previous })
}

// LosePhysicalWorkDir makes loadline start fail with err to find the path of
// its folder without links, and returns what undoes it.
func LosePhysicalWorkDir(err error) (restore func()) {
	previous := physicalWorkDir
	physicalWorkDir = func() (string, error) { return "", err }
	return func() { physicalWorkDir = previous }
}

// SetWorkDirs makes loadline start find physical as the path of its folder
// without links, and typed as the one the user went there by, and returns what
// undoes it.
func SetWorkDirs(physical, typed string) (restore func()) {
	previousPhysical, previousTyped := physicalWorkDir, typedWorkDir
	physicalWorkDir = func() (string, error) { return physical, nil }
	typedWorkDir = func() (string, error) { return typed, nil }
	return func() { physicalWorkDir, typedWorkDir = previousPhysical, previousTyped }
}

// BeforePhysicalWorkDir makes loadline start call f before it looks for the
// path of its folder without links, and returns what undoes it.
func BeforePhysicalWorkDir(f func()) (restore func()) {
	previous := physicalWorkDir
	physicalWorkDir = func() (string, error) {
		f()
		return previous()
	}
	return func() { physicalWorkDir = previous }
}

// LoseTypedWorkDir makes loadline start fail with err to find the path the
// user went to its folder by, and returns what undoes it.
func LoseTypedWorkDir(err error) (restore func()) {
	previous := typedWorkDir
	typedWorkDir = func() (string, error) { return "", err }
	return func() { typedWorkDir = previous }
}
