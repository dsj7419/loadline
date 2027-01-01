package token

import (
	"testing"
	"time"
)

// SetBeforePublish has testHookBeforePublish be f for the rest of the test.
func SetBeforePublish(t *testing.T, f func(temp string)) {
	t.Helper()

	previous := testHookBeforePublish
	testHookBeforePublish = f
	t.Cleanup(func() { testHookBeforePublish = previous })
}

// SetRotateBudget has rotateBudget be budget for the rest of the test.
func SetRotateBudget(t *testing.T, budget time.Duration) {
	t.Helper()

	previous := rotateBudget
	rotateBudget = budget
	t.Cleanup(func() { rotateBudget = previous })
}

// SetRenameToken has renameToken be rename for the rest of the test.
func SetRenameToken(t *testing.T, rename func(from, to string) error) {
	t.Helper()

	previous := renameToken
	renameToken = rename
	t.Cleanup(func() { renameToken = previous })
}
