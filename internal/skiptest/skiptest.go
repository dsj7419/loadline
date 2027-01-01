// Package skiptest skips tests, and lets one that is slow do less. A skip reads
// as a pass, so nothing else in the module skips one, which the linter holds,
// and each function that does is named after its one reason. The why it takes
// completes that reason for the log.
package skiptest

import (
	"os"
	"runtime"
	"testing"
)

// OutsideCI skips the test for something this computer lacks or is to be
// spared, which the message says. The runners of CI, which sets CI=true, can
// run it, and there a skip would pass unseen, so there the test fails.
func OutsideCI(tb testing.TB, format string, args ...any) {
	tb.Helper()
	if os.Getenv("CI") == "true" {
		tb.Fatalf("CI has to run this test: "+format, args...)
	} else {
		tb.Skipf(format, args...)
	}
}

// OnlyOn skips the test on every system but the one that runtime.GOOS calls
// system. A test for one system can also stand in a file for that system.
func OnlyOn(tb testing.TB, system, why string) {
	tb.Helper()
	if runtime.GOOS != system {
		tb.Skipf("only on %s: %s", system, why)
	}
}

// NotOn skips the test on the system that runtime.GOOS calls system.
func NotOn(tb testing.TB, system, why string) {
	tb.Helper()
	if runtime.GOOS == system {
		tb.Skipf("not on %s: %s", system, why)
	}
}

// OnlyWith returns the value of an environment variable, and skips the test
// where it is unset or empty. A step of ci.yml has to set the variable, which
// a test in cicheck holds.
func OnlyWith(tb testing.TB, variable, why string) string {
	tb.Helper()
	value := os.Getenv(variable)
	if value == "" {
		tb.Skipf("%s is unset: %s", variable, why)
	}
	return value
}

// NotInShortRun skips the test in a run with -short.
func NotInShortRun(tb testing.TB, why string) {
	tb.Helper()
	if testing.Short() {
		tb.Skipf("not in a short run: %s", why)
	}
}

// NotUnderRace skips the test under the race detector. A step of ci.yml has to
// run it without.
func NotUnderRace(tb testing.TB, why string) {
	tb.Helper()
	if UnderRace {
		tb.Skipf("not under the race detector: %s", why)
	}
}

// Scaled returns full, or reduced when the race detector or -short would make
// the full count too slow for CI.
func Scaled(full, reduced int) int {
	if UnderRace || testing.Short() {
		return reduced
	}
	return full
}
