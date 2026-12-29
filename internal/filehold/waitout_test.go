package filehold_test

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/filehold"
)

var (
	errHeld  = errors.New("held")
	errOther = errors.New("disk full")
)

// Each case scripts what the tries return, the last answer standing for every
// later one, and lists when they come on a clock that moves only while a try or
// a pause takes time.
func TestWaitOut(t *testing.T) {
	ms := func(times ...int) []time.Duration {
		var at []time.Duration
		for _, n := range times {
			at = append(at, time.Duration(n)*time.Millisecond)
		}
		return at
	}
	tests := []struct {
		name    string
		budget  time.Duration
		takes   time.Duration
		answers []error
		at      []time.Duration
		want    error
	}{
		{"nothing holds the file", time.Second, 0, []error{nil}, ms(0), nil},
		{"the hold passes", time.Second, 0, []error{errHeld, errHeld, errHeld, nil}, ms(0, 1, 3, 7), nil},
		{"another error ends it at once", time.Second, 0, []error{errOther}, ms(0), errOther},
		{"another error after a hold", time.Second, 0, []error{errHeld, errOther}, ms(0, 1), errOther},
		{"the pause doubles up to 100 ms", 500 * time.Millisecond, 0, []error{errHeld}, ms(0, 1, 3, 7, 15, 31, 63, 127, 227, 327, 427), errHeld},
		{"no try at the deadline itself", 3 * time.Millisecond, 0, []error{errHeld}, ms(0, 1), errHeld},
		{"a try just before the deadline", 3*time.Millisecond + 1, 0, []error{errHeld}, ms(0, 1, 3), errHeld},
		{"the time a try takes counts", 50 * time.Millisecond, 20 * time.Millisecond, []error{errHeld}, ms(0, 21, 43), errHeld},
		{"one try when the deadline is over", -time.Second, 0, []error{errHeld}, ms(0), errHeld},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				var at []time.Duration
				// It takes success for a hold too, which WaitOut is not to ask about.
				isHeld := func(err error) bool { return !errors.Is(err, errOther) }

				err := filehold.WaitOut(start.Add(tt.budget), isHeld, func() error {
					at = append(at, time.Since(start))
					if len(at) > len(tt.at) {
						t.Fatalf("tried at %v, want %v and no more", at, tt.at)
					}
					time.Sleep(tt.takes)
					return tt.answers[min(len(at), len(tt.answers))-1]
				})

				if !errors.Is(err, tt.want) {
					t.Errorf("WaitOut = %v, want %v", err, tt.want)
				}
				if !slices.Equal(at, tt.at) {
					t.Errorf("tried at %v, want %v", at, tt.at)
				}
			})
		})
	}
}
