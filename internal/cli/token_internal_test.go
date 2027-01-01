package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/wire"
)

// A settings write that cannot remove the backup or the new text leaves files
// that hold the new token. Rotate names each on stderr, with the advice to
// delete them, and never prints the token value itself.
func TestTokenRotate_NamesTheFilesAWriteLeftBehind(t *testing.T) {
	dir := t.TempDir() // on Linux and macOS, a path under the OS temp directory, as on Windows
	settings := filepath.Join(dir, "settings.json")
	temp := filepath.Join(dir, ".settings.json.loadline-20261121-093005.tmp")
	backup := settings + ".loadline-20261121-093005.bak"
	const newToken = "cdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcdcd"
	// What fileedit.Apply puts in LeftoverError.Left for a write it could not
	// clean up: the files that stay, named by path, not by what they hold.
	left := "the text that was to replace it is still in " + temp +
		", which could not be removed; delete that file, as it may hold a secret; " +
		"what it held before is kept in " + backup
	err := &fileedit.LeftoverError{Err: fmt.Errorf("%s: %w", settings, install.ErrChangedSincePlan), Left: left}

	reason := writeFailureReason(err)
	for _, want := range []string{temp, "may hold a secret", "delete that file", backup} {
		if !strings.Contains(reason, want) {
			t.Errorf("writeFailureReason = %q, want it to name %q", reason, want)
		}
	}
	if strings.Contains(reason, newToken) {
		t.Errorf("writeFailureReason = %q, printed the token value", reason)
	}

	var out, errOut bytes.Buffer
	r := rotation{stdio: console.IO{Out: &out, Err: &errOut}, out: console.NewPrinter(&out)}
	r.report([]fileResult{{file: settings, reason: "it could not be written: " + reason}}, nil)

	stderr := errOut.String()
	for _, want := range []string{settings, temp, backup, "may hold a secret", "delete that file"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q does not name %q", stderr, want)
		}
	}
	if whole := out.String() + stderr; strings.Contains(whole, newToken) {
		t.Errorf("rotate printed the new token: %q", whole)
	}
}

// When the history's record names the process of the server left on the old
// token, the warning names it, so the user knows which to end.
func TestTokenRotate_OldTokenErrorNamesTheRecordedProcess(t *testing.T) {
	const port = 54321 // never contacted; only the lock's record is read
	lockPath := filepath.Join(t.TempDir(), "server.lock")
	lock, err := serverlock.Acquire(context.Background(), lockPath, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if err := lock.Record(serverlock.Holder{Port: port, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}

	r := rotation{paths: config.Paths{ServerLock: lockPath}, port: port}
	got := r.oldTokenError().Error()
	if want := fmt.Sprintf("end its process, %d,", os.Getpid()); !strings.Contains(got, want) {
		t.Errorf("oldTokenError = %q, want it to name the recorded process", got)
	}
	if !strings.Contains(got, "run loadline open") || strings.Contains(got, "loadline stop") {
		t.Errorf("oldTokenError = %q, want it to advise loadline open and never loadline stop", got)
	}
}

// With no record of the process, the warning tells the user to end that
// process without naming one it cannot know.
func TestTokenRotate_OldTokenErrorWithoutARecord(t *testing.T) {
	r := rotation{paths: config.Paths{ServerLock: filepath.Join(t.TempDir(), "server.lock")}, port: 54321}
	got := r.oldTokenError().Error()
	if !strings.Contains(got, "end that process") {
		t.Errorf("oldTokenError = %q, want the generic end-the-process message", got)
	}
	if strings.Contains(got, "end its process") {
		t.Errorf("oldTokenError = %q, named a process though none is recorded", got)
	}
}

// A record for a server on another port is not the one that answers rotate's
// port, so the warning uses the generic form instead of naming that process.
func TestTokenRotate_OldTokenErrorWithARecordOnAnotherPort(t *testing.T) {
	const port = 54321 // rotate's port; never contacted
	lockPath := filepath.Join(t.TempDir(), "server.lock")
	lock, err := serverlock.Acquire(context.Background(), lockPath, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Release() })
	if err := lock.Record(serverlock.Holder{Port: port + 1, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}

	r := rotation{paths: config.Paths{ServerLock: lockPath}, port: port}
	got := r.oldTokenError().Error()
	if !strings.Contains(got, "end that process") {
		t.Errorf("oldTokenError = %q, want the generic end-the-process message", got)
	}
	if strings.Contains(got, "end its process") {
		t.Errorf("oldTokenError = %q, named a process recorded for another port", got)
	}
}

// On a computer that is too busy, no connection comes about in time. That does
// not show that the port is free: a server on the old token may have it.
func TestTokenRotate_NoConnectionInTimeIsNoFreePort(t *testing.T) {
	SetHandoverStartWait(t, 20*time.Millisecond)
	client := serverclient.Client{BaseURL: wire.BaseURL(54321), HTTP: connectsNever(t), HealthTimeout: time.Millisecond}

	if got := (rotation{}).look(t.Context(), client, client); got != portUnclear {
		t.Errorf("look() = %d, want %d, unclear", got, portUnclear)
	}
}
