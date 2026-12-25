package fspermtest_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

func TestJunction_LeadsToTheTarget(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "token"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")

	fspermtest.Junction(t, link, target)

	if data, err := os.ReadFile(filepath.Join(link, "token")); err != nil || string(data) != "x" {
		t.Errorf("read through the junction = %q, %v; want the target's file", data, err)
	}
}

// A junction that Windows refuses, here because the link's name is taken, may
// cost a developer a test, but never CI, whose log does not show a skip.
func TestJunction_RefusedFailsInCIAndSkipsElsewhere(t *testing.T) {
	for ci, want := range map[string]outcome{"true": {failed: true}, "": {skipped: true}} {
		t.Run("CI="+ci, func(t *testing.T) {
			t.Setenv("CI", ci)
			taken := filepath.Join(t.TempDir(), "taken")
			if err := os.WriteFile(taken, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			target := t.TempDir()

			got := outcomeOf(t, func(tb testing.TB) {
				tb.Helper()
				fspermtest.Junction(tb, taken, target)
			})

			if got != want {
				t.Errorf("a refused junction: %+v, want %+v", got, want)
			}
		})
	}
}

// outcome is how a helper ended the test it was given.
type outcome struct{ failed, skipped bool }

// stopped is a test whose end is recorded rather than reported.
type stopped struct {
	testing.TB
	outcome outcome
}

func (s *stopped) Fatalf(string, ...any) {
	s.outcome.failed = true
	runtime.Goexit()
}

func (s *stopped) Skipf(string, ...any) {
	s.outcome.skipped = true
	runtime.Goexit()
}

// outcomeOf runs helper on a goroutine of its own, which is what a test that
// ends early gives up.
func outcomeOf(t *testing.T, helper func(testing.TB)) outcome {
	t.Helper()
	s := &stopped{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		helper(s)
	}()
	<-done
	return s.outcome
}
