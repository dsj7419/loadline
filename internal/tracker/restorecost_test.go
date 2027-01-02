package tracker_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// longHistory returns sessions that ended one every twenty minutes up to t0.
// Each three ran in one process, where /clear ended the first two.
func longHistory(sessions int) tracker.Restored {
	restored := make([]domain.Session, sessions)
	for i := range restored {
		endedAt := t0.Add(-time.Duration(sessions-i) * 20 * time.Minute)
		restored[i] = domain.Session{
			ID: domain.SessionID(fmt.Sprintf("s%04d", i)), Dir: dirA, PID: pidA + i/3, State: domain.StateEnded, EndReason: "clear",
			StartedAt: endedAt.Add(time.Second - 20*time.Minute), StateAt: endedAt, LastSeenAt: endedAt, EndedAt: endedAt,
		}
		if i%3 == 2 {
			restored[i].EndReason = "prompt_input_exit"
		}
	}
	return tracker.Restored{Sessions: restored}
}

// BenchmarkTracker_RestoreALongHistory measures a start with what a store kept
// of months. Until it is done, the dashboard has nothing to show.
func BenchmarkTracker_RestoreALongHistory(b *testing.B) {
	for _, sessions := range []int{1000, 3000, 9000} {
		b.Run(fmt.Sprintf("%d sessions", sessions), func(b *testing.B) {
			history := longHistory(sessions)
			b.ReportAllocs()

			for b.Loop() {
				tr := tracker.New(clocktest.New(t0).Now, tracker.Config{Location: testZone, Ticker: &fakeTicker{}}, nil)
				tr.Restore(history)
				tr.Close()
			}
		})
	}
}
