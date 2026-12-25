package datadir

import (
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

// errHeld is how a read of a file whose deletion is pending fails.
var errHeld = fmt.Errorf("read the owner of token: %w", windows.ERROR_ACCESS_DENIED)

// A computer that stalls for longer than the budget holds up whoever is
// deleting the file as well. Nothing has been waited for then, so the
// refusal that ends the stall is no verdict: the file is looked at again.
func TestSettle_AStallIsNotTimeSpentWaitingForTheFile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		attempts := 0

		err := settle(func() error {
			attempts++
			if attempts == 1 {
				time.Sleep(beyondSettle)
				return errHeld
			}
			return nil
		})

		if err != nil || attempts != 2 {
			t.Errorf("settle = %v after %d attempts; want nil after 2, the file having gone after the stall", err, attempts)
		}
	})
}

// A refusal that lasts is returned after as many attempts as the pauses
// leave room for, however long each of them takes, so that a slow computer
// neither cuts the wait short nor makes it endless.
func TestSettleWithin_GivesUpOnALastingRefusalAfterItsPauses(t *testing.T) {
	for _, tc := range []struct {
		name     string
		budget   time.Duration
		takes    time.Duration
		attempts int
		paused   time.Duration
	}{
		{"one of Loadline's files", settleBudget, 0, 15, 463 * time.Millisecond},
		{"one of Loadline's files, on a slow computer", settleBudget, beyondSettle, 15, 463 * time.Millisecond},
		{"a leftover name", leftoverBudget, 0, 7, 63 * time.Millisecond},
		{"a leftover name, on a slow computer", leftoverBudget, beyondSettle, 7, 63 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				attempts, begun := 0, time.Now()

				err := settleWithin(tc.budget, func() error {
					attempts++
					time.Sleep(tc.takes)
					return errHeld
				})

				paused := time.Since(begun) - time.Duration(attempts)*tc.takes
				if !errors.Is(err, errHeld) || attempts != tc.attempts || paused != tc.paused {
					t.Errorf("settleWithin = %v after %d attempts and %v of pauses; want the refusal after %d and %v",
						err, attempts, paused, tc.attempts, tc.paused)
				}
			})
		})
	}
}
