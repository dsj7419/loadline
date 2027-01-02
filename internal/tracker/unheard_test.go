package tracker_test

import (
	"math/rand/v2"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// Whatever came before, neither a list nor the giving up leaves a session that
// Unheard finds. With one that it went on finding, the others of its account would
// be given up at the first look after a long sleep.
func TestTracker_NoSessionIsUnheardOnceListedOrGivenUp(t *testing.T) {
	const day = 86400
	r := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // G404: a fixed seed makes every run check the same cases
	found := 0
	for range 1500 {
		h := newHarness(t, tracker.Config{})
		failed := domain.NewSession(s3, dirA, at(0))
		failed.Kind, failed.State, failed.PID = domain.KindBackground, domain.StateError, pidA
		h.tr.Restore(tracker.Restored{Sessions: []domain.Session{failed}})
		sec := 0
		for range 1 + r.IntN(8) {
			sec += oneOf(r, 1, 20, 40, 3600, 50000)
			h.clock.Set(at(sec))
			id, dir := oneOf(r, s1, s2, s3), oneOf(r, dirA, dirA, dirB)
			switch r.IntN(4) {
			case 0:
				h.tr.ApplyPoll(dir, at(sec), []domain.Poll{{
					At: at(sec), Dir: dir, Session: id, PID: oneOf(r, 0, pidA, pidB), Kind: oneOf(r, domain.KindInteractive, domain.KindBackground),
					Status: oneOf(r, "busy", "waiting", "idle"), BgState: oneOf(r, "working", "blocked", "done", "failed", "stopped"),
				}})
			case 1:
				h.tr.Apply(statusLine(sec-r.IntN(30), id))
			default:
				h.tr.Apply(onDir(hook(sec-r.IntN(30), id, oneOf(r, "SessionStart", "PermissionRequest", "PostToolUse", "Stop", "StopFailure", "SessionEnd")), dir))
			}
		}

		sec += r.IntN(2 * day)
		h.clock.Set(at(sec))
		if h.tr.Unheard(dirA) {
			found++
		}
		how := oneOf(r, "a list", "the giving up")
		if how == "a list" {
			h.tr.ApplyPoll(dirA, at(sec), []domain.Poll{busyPoll(sec, s2)})
		} else {
			h.tr.GiveUp(dirA)
		}
		if h.tr.Unheard(dirA) {
			t.Fatalf("after %s at %d s, a session without a sign is found still: %+v", how, sec, h.tr.Snapshot().Sessions)
		}
	}
	if found < 300 {
		t.Errorf("only %d pasts had a session without a sign for a day, too few to tell", found)
	}
}

func oneOf[T any](r *rand.Rand, options ...T) T { return options[r.IntN(len(options))] }
