package tracker

import "github.com/dsj7419/loadline/internal/domain"

// CallsHeld exposes how many model calls the tracker holds for the credit
// estimates of dir's account, so the external tests can pin the bound.
func CallsHeld(t *Tracker, dir domain.ConfigDir) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	if entry, ok := t.accounts[dir]; ok {
		return len(entry.credits.calls)
	}
	return 0
}

// Locked reports whether the tracker's lock is held, so that a test can tell
// while something it holds up is under way.
func Locked(t *Tracker) bool {
	if !t.mu.TryLock() {
		return true
	}
	t.mu.Unlock()
	return false
}
