package skiptest_test

import (
	"fmt"
	"testing"

	"github.com/dsj7419/loadline/internal/skiptest"
)

// ending is a test whose end is recorded rather than reported.
type ending struct {
	testing.TB
	how string
}

func (e *ending) Skipf(format string, args ...any) {
	e.how += "skipped: " + fmt.Sprintf(format, args...)
}

func (e *ending) Fatalf(format string, args ...any) {
	e.how += "failed: " + fmt.Sprintf(format, args...)
}

func TestOutsideCI_SkipsTheTestButFailsItInCI(t *testing.T) {
	for ci, want := range map[string]string{
		"":     "skipped: there is no zsh",
		"true": "failed: CI has to run this test: there is no zsh",
	} {
		t.Setenv("CI", ci)
		e := &ending{TB: t}
		if skiptest.OutsideCI(e, "there is no %s", "zsh"); e.how != want {
			t.Errorf("with CI=%q the test ended as %q, want %q", ci, e.how, want)
		}
	}
}
