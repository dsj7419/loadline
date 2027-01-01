package token

import (
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/vartest"
)

// SetBeforePublish has testHookBeforePublish be f for the rest of the test.
func SetBeforePublish(t *testing.T, f func(temp string)) {
	t.Helper()
	vartest.Set(t, &testHookBeforePublish, f)
}

// SetRotateBudget has rotateBudget be budget for the rest of the test.
func SetRotateBudget(t *testing.T, budget time.Duration) {
	t.Helper()
	vartest.Set(t, &rotateBudget, budget)
}

// SetRenameToken has renameToken be rename for the rest of the test.
func SetRenameToken(t *testing.T, rename func(from, to string) error) {
	t.Helper()
	vartest.Set(t, &renameToken, rename)
}
