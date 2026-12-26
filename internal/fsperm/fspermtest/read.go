package fspermtest

import (
	"os"
	"testing"
	"time"
)

const (
	// readPatience is how long ReadWhenPlaced waits out a sharing violation, and
	// readPause how long it waits between tries.
	readPatience = 5 * time.Second
	readPause    = 5 * time.Millisecond
)

// ReadWhenPlaced reads the file at path, which a rename has just put there. For
// a moment after the new name appears, the rename that put it there still holds
// the file, as a virus scanner may too, and Windows refuses to open it for
// reading; that refusal is waited out. The caller waits for the file to appear;
// this waits out the hold. It does not return on any other error, or once the
// patience runs out.
func ReadWhenPlaced(tb testing.TB, path string) []byte {
	tb.Helper()
	deadline := time.Now().Add(readPatience)
	for {
		data, err := os.ReadFile(path) //nolint:gosec // G304: path is a file in the test's own temp dir
		if err == nil {
			return data
		}
		if !IsSharingViolation(err) || time.Now().After(deadline) {
			tb.Fatalf("read %s: %v", path, err)
		}
		time.Sleep(readPause)
	}
}
