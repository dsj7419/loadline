package skiptest_test

import (
	"flag"
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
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

func TestOnlyOnAndNotOn_SkipByTheSystem(t *testing.T) {
	here, elsewhere := &ending{TB: t}, &ending{TB: t}

	skiptest.OnlyOn(here, runtime.GOOS, "a")
	skiptest.NotOn(here, "plan9", "b")
	skiptest.OnlyOn(elsewhere, "plan9", "c")
	skiptest.NotOn(elsewhere, runtime.GOOS, "d")

	if here.how != "" {
		t.Errorf("a test that belongs here ended as %q, want it run", here.how)
	}
	if want := "skipped: only on plan9: cskipped: not on " + runtime.GOOS + ": d"; elsewhere.how != want {
		t.Errorf("the tests that do not belong here ended as %q, want %q", elsewhere.how, want)
	}
}

func TestOnlyWith_SkipsWithoutTheVariable(t *testing.T) {
	for value, want := range map[string]string{"": "skipped: LOADLINE_TEST_ONLY_WITH is unset: set it", "R:/x": ""} {
		t.Setenv("LOADLINE_TEST_ONLY_WITH", value)
		e := &ending{TB: t}
		if got := skiptest.OnlyWith(e, "LOADLINE_TEST_ONLY_WITH", "set it"); got != value || e.how != want {
			t.Errorf("with the variable set to %q, OnlyWith = %q and the test ended as %q, want %q", value, got, e.how, want)
		}
	}
}

func TestNotInShortRunAndScaled_GoByTheFlag(t *testing.T) {
	before := flag.Lookup("test.short").Value.String()
	t.Cleanup(func() { _ = flag.Set("test.short", before) })
	for short, want := range map[string]string{"true": "skipped: not in a short run: slow", "false": ""} {
		if err := flag.Set("test.short", short); err != nil {
			t.Fatal(err)
		}
		e := &ending{TB: t}
		if skiptest.NotInShortRun(e, "slow"); e.how != want {
			t.Errorf("with -short=%s the test ended as %q, want %q", short, e.how, want)
		}
		count := 9
		if short == "true" || skiptest.UnderRace {
			count = 2
		}
		if got := skiptest.Scaled(9, 2); got != count {
			t.Errorf("with -short=%s Scaled(9, 2) = %d, want %d", short, got, count)
		}
	}
}

func TestNotUnderRace_SkipsUnderIt(t *testing.T) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Fatal("the test binary does not say how it was built")
	}
	want := ""
	if slices.Contains(info.Settings, debug.BuildSetting{Key: "-race", Value: "true"}) {
		want = "skipped: not under the race detector: slow"
	}
	e := &ending{TB: t}
	if skiptest.NotUnderRace(e, "slow"); e.how != want {
		t.Errorf("the test ended as %q, want %q", e.how, want)
	}
}
