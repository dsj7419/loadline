package costtest_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/costtest"
)

// recorder is a costtest.T that keeps the errors it is given.
type recorder struct{ errors []string }

func (*recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

// sink keeps the work below from being optimized away.
var sink int

// work takes steps steps.
func work(steps int) {
	sum := 0
	for i := range steps {
		sum += i
	}
	sink += sum
}

// This test and the next do real work on the real clock, which alone shows that
// AssertLinear sees a real cost. A stall falls into one round, and it would take
// four of the seven to decide either test.
func TestAssertLinear_PassesALinearCost(t *testing.T) {
	var r recorder

	costtest.AssertLinear(&r, 100_000, "steps", func(size int) func() {
		return func() { work(size) }
	})

	if len(r.errors) != 0 {
		t.Errorf("errors %q for a linear cost, want none", r.errors)
	}
}

func TestAssertLinear_FailsAQuadraticCost(t *testing.T) {
	var r recorder
	var built []int

	costtest.AssertLinear(&r, 1000, "items", func(size int) func() {
		built = append(built, size)
		return func() { work(size * size) }
	})

	if !slices.Equal(built, []int{1000, 4000}) {
		t.Errorf("built the operation at %v, want at n and 4n", built)
	}
	if len(r.errors) != 1 || !strings.Contains(r.errors[0], "at 1000 items") || !strings.Contains(r.errors[0], "at 4000") {
		t.Errorf("errors %q for a quadratic cost, want one naming both sizes", r.errors)
	}
}

// roundCounter tells an operation which of AssertLinear's rounds it runs in. A
// round times the smaller size and then the larger, so the smaller running
// after the larger begins the next round.
type roundCounter struct {
	round       int
	afterLarger bool
}

// ran notes a run at the larger size or the smaller, and returns the round
// it falls in, counting from 0.
func (c *roundCounter) ran(larger bool) int {
	if c.afterLarger && !larger {
		c.round++
	}
	c.afterLarger = larger
	return c.round
}

// How long an operation takes at n in the tests below, and at 4n: a nanosecond
// under the limit of 8 times as long, or at the limit itself.
const (
	atN        = 4 * time.Millisecond
	underLimit = 8*atN - time.Nanosecond
	atLimit    = 8 * atN
)

// errorsOnFakeClock returns the errors AssertLinear reports for an operation
// that takes atN at n and at4N at 4n, where disturbed turns that cost into what
// a run takes by the clock. That is the clock of a synctest bubble, which moves
// only while the operation sleeps, so the times are exact however busy the
// machine is.
func errorsOnFakeClock(t *testing.T, at4N time.Duration, disturbed func(cost time.Duration, round int, larger bool) time.Duration) []string {
	t.Helper()
	const n = 100
	var r recorder
	synctest.Test(t, func(*testing.T) {
		var rounds roundCounter
		costtest.AssertLinear(&r, n, "items", func(size int) func() {
			cost, larger := atN, size > n
			if larger {
				cost = at4N
			}
			return func() { time.Sleep(disturbed(cost, rounds.ran(larger), larger)) }
		})
	})
	return r.errors
}

// A stall at the larger size raises its round's proportion, so a cost that
// passes still passes; one at the smaller lowers it, so a cost that fails still
// fails. The three stalled rounds all come among the first five, so a call of
// five rounds, whose median three stalls decide, fails those rows.
func TestAssertLinear_StallsInUpToThreeRoundsDecideNothing(t *testing.T) {
	for _, tt := range []struct {
		name string
		at4N time.Duration
		// atLarger is whether the stalls come at the larger size or the
		// smaller, and rounds which rounds they come in.
		atLarger bool
		rounds   []int
		fails    bool
	}{
		{name: "under the limit, at the larger size in round 0", at4N: underLimit, atLarger: true, rounds: []int{0}},
		{name: "under the limit, at the larger size in round 3", at4N: underLimit, atLarger: true, rounds: []int{3}},
		{name: "under the limit, at the larger size in round 6", at4N: underLimit, atLarger: true, rounds: []int{6}},
		{name: "under the limit, at the larger size in rounds 0, 2 and 4", at4N: underLimit, atLarger: true, rounds: []int{0, 2, 4}},
		{name: "at the limit, at the smaller size in round 0", at4N: atLimit, rounds: []int{0}, fails: true},
		{name: "at the limit, at the smaller size in round 3", at4N: atLimit, rounds: []int{3}, fails: true},
		{name: "at the limit, at the smaller size in round 6", at4N: atLimit, rounds: []int{6}, fails: true},
		{name: "at the limit, at the smaller size in rounds 0, 2 and 4", at4N: atLimit, rounds: []int{0, 2, 4}, fails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stalled := make(map[int]bool)

			errors := errorsOnFakeClock(t, tt.at4N, func(cost time.Duration, round int, larger bool) time.Duration {
				if larger == tt.atLarger && slices.Contains(tt.rounds, round) && !stalled[round] {
					stalled[round] = true
					cost += 200 * time.Millisecond
				}
				return cost
			})

			if failed := len(errors) != 0; failed != tt.fails {
				t.Errorf("errors %q for a cost that stalled (%s), want failed %t", errors, tt.name, tt.fails)
			}
		})
	}
}

// A machine that slows partway through, as when other work starts beside the
// test, slows both sizes from then on. Here it runs at half the speed from the
// time at the larger size in one round on, so that round alone is taken at two
// speeds. That decides nothing, whichever round it begins in, while a cost at
// the limit still fails. The fastest time at each size, or the median time at
// each size, would come from rounds at different speeds: from round 0 the one,
// and from the middle round the other, would fail the cost under the limit.
func TestAssertLinear_AMachineThatSlowsPartwayDecidesNothing(t *testing.T) {
	for _, tt := range []struct {
		name string
		at4N time.Duration
		// from is the round whose time at the larger size is the first taken
		// on the slower machine.
		from  int
		fails bool
	}{
		{name: "under the limit, from round 0", at4N: underLimit, from: 0},
		{name: "under the limit, from round 3", at4N: underLimit, from: 3},
		{name: "at the limit, from round 0", at4N: atLimit, from: 0, fails: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			slowed := false

			errors := errorsOnFakeClock(t, tt.at4N, func(cost time.Duration, round int, larger bool) time.Duration {
				if round == tt.from && larger {
					slowed = true
				}
				if slowed {
					cost *= 2
				}
				return cost
			})

			if failed := len(errors) != 0; failed != tt.fails {
				t.Errorf("errors %q for a cost on a machine that slowed partway (%s), want failed %t", errors, tt.name, tt.fails)
			}
		})
	}
}

// Go's clock on Windows can step 15.6 ms at a time. By such a clock a single run
// at n mostly takes no time at all, and one at 4n infinitely many times as long.
func TestAssertLinear_ACoarseClockDecidesNothing(t *testing.T) {
	const step = 15600 * time.Microsecond
	var sinceStep time.Duration

	errors := errorsOnFakeClock(t, 4*atN, func(cost time.Duration, _ int, _ bool) time.Duration {
		sinceStep += cost
		steps := sinceStep.Truncate(step)
		sinceStep -= steps
		return steps
	})

	if len(errors) != 0 {
		t.Errorf("errors %q for a linear cost on a coarse clock, want none", errors)
	}
}
