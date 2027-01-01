package datadir

import (
	"errors"
	"time"

	"github.com/dsj7419/loadline/internal/filehold"
)

const (
	// settleBudget bounds the pauses Loadline makes for one of its files that
	// Windows refuses to open while another Loadline process deletes it. A
	// deletion takes far less; the budget covers a scanner's brief hold.
	settleBudget = 500 * time.Millisecond
	// leftoverBudget bounds the pauses Make makes to remove a temporary name
	// left beside one of Loadline's files while something holds it. What it
	// cannot remove by then it leaves for a later run.
	leftoverBudget = 100 * time.Millisecond
	// maxSettleDelay caps the pause between attempts.
	maxSettleDelay = 50 * time.Millisecond
)

// errMoreNames is how a look at one of Loadline's files says that it has a
// name besides its own and its own temporary ones. The token has another
// for a moment: another caller has linked it into place from its temporary
// file, and the look came between the link and that name's removal.
var errMoreNames = errors.New("the file has more than one name")

// settle runs op, which reads or changes one of Loadline's files, and runs
// it again after a growing pause while it fails in a way that may pass,
// until settleBudget is spent.
//
// For a refusal, what counts against the budget is the pauses, each by the
// length it was meant to have, and not the time that passes. A computer that
// stalls holds up whoever is deleting the file as well, so a stall during op
// or a pause makes settle later but leaves it no fewer attempts, and the
// budget sets how many there are, however slow each is.
//
// Windows refuses to open a file whose deletion is pending, until the last
// handle on it closes, with "access denied": a spooled event for a moment
// while a drain deletes it, an old log while a rotation replaces it, or the
// history's write-ahead log while the server closes it. Once such a file is
// gone, op fails with fs.ErrNotExist, and the caller leaves the file out. A
// refusal that outlasts the budget is returned as it is, for the caller to
// judge. The file is looked at again, which only a deletion still pending
// refuses. One of Loadline's own files that is being deleted is then an
// error, naming the file (ownRefusal), and a temporary name passed over
// (temporaryRefusal). Either one that keeps the user out is refused in a
// sentence that says what to do.
//
// A second name (errMoreNames) is returned only from an attempt that began
// after an earlier one found it too, however long either took, so op runs
// once more when the first that finds it ends after the budget. Here the
// budget is the time that passes, which costs no file its chance: the token
// has a second name for an instant alone, while another caller links it into
// place, so only one attempt can find it: the next finds the token's
// temporary name gone, or the token in place. A name elsewhere lasts, and
// the next attempt finds it again.
func settle(op func() error) error {
	return settleWithin(settleBudget, op)
}

// settleWithin is settle with budget in place of settleBudget.
func settleWithin(budget time.Duration, op func() error) error {
	return settleWhile(filehold.Transient, budget, op)
}

// settleWhile is settleWithin for the failures that mayPass reports.
func settleWhile(mayPass func(error) bool, budget time.Duration, op func() error) error {
	begun := time.Now()
	var paused time.Duration
	delay := time.Millisecond
	foundMoreNames := false
	for {
		err := op()
		switch {
		case errors.Is(err, errMoreNames):
			if foundMoreNames && time.Since(begun)+delay >= budget {
				return err
			}
			foundMoreNames = true
		case !mayPass(err) || paused+delay >= budget:
			return err
		}
		time.Sleep(delay)
		paused += delay
		delay = min(2*delay, maxSettleDelay)
	}
}
