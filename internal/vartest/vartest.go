// Package vartest puts a stand-in in place of a variable for the rest of a
// test.
package vartest

import "testing"

// Set has *variable be value until the test ends.
func Set[T any](tb testing.TB, variable *T, value T) {
	tb.Helper()
	previous := *variable
	*variable = value
	tb.Cleanup(func() { *variable = previous })
}
