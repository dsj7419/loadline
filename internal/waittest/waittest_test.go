package waittest_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/waittest"
)

// ending is a test whose end is kept rather than reported.
type ending struct {
	testing.TB
	why string
}

func (e *ending) Fatalf(format string, args ...any) {
	e.why = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// Cleanup runs f at once, as if the test ended here.
func (e *ending) Cleanup(f func()) { f() }

func TestAWaitForWhatNeverComesEndsTheTest(t *testing.T) {
	for what, wait := range map[string]func(tb testing.TB){
		"high tide": func(tb testing.TB) { tb.Helper(); waittest.For(tb, "high tide", func() bool { return false }) },
		"low tide":  func(tb testing.TB) { tb.Helper(); waittest.Receive(tb, "low tide", make(chan int)) },
		"the loop to return": func(tb testing.TB) {
			tb.Helper()
			waittest.Run(tb, func(context.Context) { time.Sleep(waittest.HangBound + time.Millisecond) })
		},
	} {
		synctest.Test(t, func(t *testing.T) {
			e := &ending{TB: t}
			go func() {
				wait(e)
				e.why += "went on"
			}()
			time.Sleep(waittest.HangBound + time.Second)
			synctest.Wait()

			if want := "waited 30s for " + what; e.why != want {
				t.Errorf("the test ended as %q, want %q", e.why, want)
			}
		})
	}
}
