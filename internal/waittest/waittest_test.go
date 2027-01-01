package waittest_test

import (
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

func TestAWaitForWhatNeverComesEndsTheTest(t *testing.T) {
	for name, wait := range map[string]func(tb testing.TB){
		"For":     func(tb testing.TB) { tb.Helper(); waittest.For(tb, "the tide", func() bool { return false }) },
		"Receive": func(tb testing.TB) { tb.Helper(); waittest.Receive(tb, "the tide", make(chan int)) },
	} {
		synctest.Test(t, func(t *testing.T) {
			e := &ending{TB: t}
			go func() {
				wait(e)
				e.why += "went on"
			}()
			time.Sleep(waittest.HangBound + time.Second)
			synctest.Wait()

			if want := "waited 30s for the tide"; e.why != want {
				t.Errorf("%s ended the test as %q, want %q", name, e.why, want)
			}
		})
	}
}
