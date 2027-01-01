package daemon

import (
	"testing"
	"time"
)

func TestBootTime_IsAStableMomentInThePast(t *testing.T) {
	first, err := bootTime()
	if err != nil {
		t.Fatalf("bootTime: %v", err)
	}
	second, err := bootTime()
	if err != nil {
		t.Fatalf("bootTime: %v", err)
	}

	if now := time.Now(); !first.Before(now) || first.Before(time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("bootTime = %v, want a moment before now (%v)", first, now)
	}
	// Derived from the uptime on some systems, it may move by a little.
	if drift := second.Sub(first).Abs(); drift > time.Second {
		t.Errorf("bootTime moved by %v between two calls, want the same moment", drift)
	}
}
