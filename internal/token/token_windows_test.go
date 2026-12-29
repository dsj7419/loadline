package token_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/token"
)

// Rotate renames the new token over the old one, which Windows refuses while
// another process holds the file open, as a reader or an antivirus scanner
// does for a moment. Here a reader lets go only once Rotate has been refused a
// few times, so that Rotate has to wait for it, however slow the computer is.
func TestRotateToken_WaitsOutAReaderThatHoldsTheFile(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "token")
	old, err := token.Ensure(path)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	reader, err := os.Open(path)
	if err != nil {
		t.Fatalf("hold the token open: %v", err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	refused := 0
	token.SetRenameToken(t, func(from, to string) error {
		err := os.Rename(from, to)
		if err != nil {
			if refused++; refused == 3 {
				_ = reader.Close()
			}
		}
		return err
	})

	var got []byte
	deadlinetest.Waited(t, func() { got, err = token.Rotate(path) })
	if err != nil {
		t.Fatalf("Rotate did not wait out the reader, refused %d times: %v", refused, err)
	}
	if refused != 3 {
		t.Errorf("Windows refused %d renames, want 3 before the reader let go", refused)
	}
	if bytes.Equal(got, old) {
		t.Error("Rotate returned the old token, want a new one")
	}
	if onDisk := fspermtest.ReadWhenPlaced(t, path); !bytes.Equal(onDisk, got) {
		t.Errorf("token file holds %q, Rotate returned %q", onDisk, got)
	}
}

// A rename over the token can fail with a lock violation, which filehold.Held
// names but Transient does not. Rotate must retry past it, as it would a
// sharing or access-denied refusal, and then replace the token.
func TestRotateToken_WaitsOutALockViolation(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "token")
	old, err := token.Ensure(path)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	var calls atomic.Int32
	token.SetRenameToken(t, func(from, to string) error {
		if calls.Add(1) == 1 {
			return windows.ERROR_LOCK_VIOLATION
		}
		return os.Rename(from, to)
	})

	got, err := token.Rotate(path)
	if err != nil {
		t.Fatalf("Rotate did not retry past the lock violation: %v", err)
	}
	if bytes.Equal(got, old) {
		t.Error("Rotate returned the old token, want a new one")
	}
	if calls.Load() < 2 {
		t.Errorf("Rotate renamed %d times, want it to retry after the lock violation", calls.Load())
	}
	if onDisk := fspermtest.ReadWhenPlaced(t, path); !bytes.Equal(onDisk, got) {
		t.Errorf("token file holds %q, Rotate returned %q", onDisk, got)
	}
}

// When a hold never lets go, Rotate retries until its budget runs out and then
// returns the refusal rather than wait for ever.
func TestRotateToken_GivesUpWhenAHoldOutlastsTheBudget(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "token")
	if _, err := token.Ensure(path); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	token.SetRotateBudget(t, 40*time.Millisecond)
	var calls atomic.Int32
	token.SetRenameToken(t, func(string, string) error {
		calls.Add(1)
		return windows.ERROR_LOCK_VIOLATION
	})

	start := time.Now()
	_, err := token.Rotate(path)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("Rotate replaced the token though the hold never let go")
	}
	if !strings.Contains(err.Error(), "replace the token file") {
		t.Errorf("Rotate error = %v, want it to say it could not replace the token file", err)
	}
	if calls.Load() < 2 {
		t.Errorf("Rotate renamed %d times, want it to retry before giving up", calls.Load())
	}
	if elapsed > time.Second {
		t.Errorf("Rotate waited %v, far past its %v budget", elapsed, 40*time.Millisecond)
	}
}

// Two callers, step by step, as the concurrent test only meets them now and
// then: the first has written its token to its temporary file and not yet
// linked it into place when the second prepares the directory and
// publishes a token of its own. The second leaves the first's file as it
// is, private as the directory made it, which its list shows: the private
// one with its entries in another order, which a rewrite would change. The
// first then takes the token the second published.
func TestEnsureToken_LeavesTheFileAnotherCallerIsWritingAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "token")
	var second []byte
	var before, after fspermtest.List
	calls := 0
	token.SetBeforePublish(t, func(temp string) {
		calls++
		if calls > 1 {
			return
		}
		before = fspermtest.PrivateInAnotherOrder(t, temp)
		second = ensureToken(t, path)
		after = fspermtest.AccessList(t, temp)
	})

	first := ensureToken(t, path)

	if !after.Equal(before) {
		t.Errorf("the second caller changed the access list of the first's file from %s to %s", before, after)
	}
	if !bytes.Equal(first, second) {
		t.Errorf("the first caller got %q, the second %q; want one token", first, second)
	}
}
