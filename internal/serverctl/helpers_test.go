package serverctl_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
)

// The run is sealed, so that a test that loses its port or its server, as a
// mutant of the code under test can make it, reaches nothing of the user's. A
// copy of the test binary that stands in for a server's process waits until its
// test ends it.
func TestMain(m *testing.M) {
	hermetictest.StandIn()
	exetest.Hold()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) { os.Exit(sealed.Finish(code)) }))
}

// hangBound is how long a wait in these tests lasts before the run is taken
// to have hung. It decides nothing: each wait ends as soon as what it waits
// for holds.
const hangBound = 30 * time.Second

var t0 = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)

// healthy is a server's health answer.
const healthy = `{"app":"loadline","version":"0.1.1"}`

// scripted is a server without a port, for a test whose time is synctest's.
type scripted struct {
	t      *testing.T
	answer func(*http.Request) (*http.Response, error)
	// asked holds each request, as its method and path.
	asked []string
}

// RoundTrip answers r, whose sender waits for it, so that no two overlap.
func (s *scripted) RoundTrip(r *http.Request) (*http.Response, error) {
	s.asked = append(s.asked, r.Method+" "+r.URL.Path)
	return s.answer(r)
}

func (s *scripted) client() serverclient.Client {
	s.t.Helper()
	return serverclient.Client{BaseURL: "http://127.0.0.1:1", HTTP: &http.Client{Transport: s}, HealthTimeout: time.Second}
}

func answerOK(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}

// waitFor waits until cond holds, and fails the test if it does not within
// hangBound.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(hangBound); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited %v for %s", hangBound, what)
		}
	}
}

func receiveWithin[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(hangBound):
		t.Fatalf("nothing received within %v", hangBound)
		var zero T
		return zero
	}
}

// leaveLock makes the lock's file at path hold record, unless that is the zero
// Holder, and holds the lock until the test ends when held says so. Otherwise
// it leaves the file as a server that crashed does.
func leaveLock(t *testing.T, path string, record serverlock.Holder, held bool) {
	t.Helper()
	if !held {
		var contents []byte
		if record != (serverlock.Holder{}) {
			var err error
			if contents, err = json.Marshal(record); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(path, contents, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	lock, err := serverlock.Acquire(t.Context(), path, 0, nil)
	if err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if record == (serverlock.Holder{}) {
		return
	}
	if err := lock.Record(record); err != nil {
		t.Fatalf("Record: %v", err)
	}
}

// readLock returns what the lock's file at path holds.
func readLock(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}
