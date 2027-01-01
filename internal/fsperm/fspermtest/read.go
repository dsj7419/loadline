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
// a moment after that, the rename still holds the file, as a virus scanner may
// too, and Windows refuses to open it for reading. ReadWhenPlaced waits that
// out, for up to readPatience. Any other error fails tb.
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
