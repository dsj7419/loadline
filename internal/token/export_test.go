package token

import (
	"testing"
	"time"
)

// SetBeforePublish runs f, for the rest of the test, each time Ensure has
// written a new token to its temporary file, at temp, and is about to link it
// into place.
func SetBeforePublish(t *testing.T, f func(temp string)) {
	t.Helper()

	previous := testHookBeforePublish
	testHookBeforePublish = f
	t.Cleanup(func() { testHookBeforePublish = previous })
}

// SetRotateBudget shortens how long Rotate waits out a hold on the token file,
// and the longest pause between tries, so a test can reach the give-up without
// waiting out the whole default budget. It lasts the rest of the test.
func SetRotateBudget(t *testing.T, budget, maxDelay time.Duration) {
	t.Helper()

	previousBudget, previousDelay := rotateBudget, maxRotateDelay
	rotateBudget, maxRotateDelay = budget, maxDelay
	t.Cleanup(func() { rotateBudget, maxRotateDelay = previousBudget, previousDelay })
}

// SetRenameToken replaces how Rotate renames the new token over the old file,
// so a test can drive the retry a Windows hold triggers, for the rest of the
// test.
func SetRenameToken(t *testing.T, rename func(from, to string) error) {
	t.Helper()

	previous := renameToken
	renameToken = rename
	t.Cleanup(func() { renameToken = previous })
}
