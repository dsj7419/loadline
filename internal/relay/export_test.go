package relay

import (
	"testing"
	"time"
)

// TapSendTimeout returns the bound on the tap's post.
func TapSendTimeout() time.Duration { return tapSendTimeout }

// HookSendTimeout returns the bound on the hook's post.
func HookSendTimeout() time.Duration { return hookSendTimeout }

// SetTapSendTimeout replaces the bound on the tap's post for the rest of the
// test.
func SetTapSendTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()

	previous := tapSendTimeout
	tapSendTimeout = timeout
	t.Cleanup(func() { tapSendTimeout = previous })
}

// SetHookSendTimeout replaces the bound on the hook's post for the rest of
// the test.
func SetHookSendTimeout(t *testing.T, timeout time.Duration) {
	t.Helper()

	previous := hookSendTimeout
	hookSendTimeout = timeout
	t.Cleanup(func() { hookSendTimeout = previous })
}
