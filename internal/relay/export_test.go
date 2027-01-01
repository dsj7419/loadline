package relay

import (
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/vartest"
)

// TapSendTimeout returns the bound on the tap's post.
func TapSendTimeout() time.Duration { return tapSendTimeout }

// HookSendTimeout returns the bound on the hook's post.
func HookSendTimeout() time.Duration { return hookSendTimeout }

// SetTapSendTimeout replaces the bound on the tap's post for the rest of the
// test.
func SetTapSendTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()
	vartest.Set(t, &tapSendTimeout, timeout)
}

// SetHookSendTimeout replaces the bound on the hook's post for the rest of
// the test.
func SetHookSendTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()
	vartest.Set(t, &hookSendTimeout, timeout)
}
