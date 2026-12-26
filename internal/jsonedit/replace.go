package jsonedit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// ErrInterrupted means the context ended while Apply or ReadWhenFree waited
// for another program. Nothing was written to the file.
var ErrInterrupted = errors.New("interrupted while it waited for another program to let go of the file; nothing was written to it")

// LeftoverError is why an edit failed, with what the edit leaves beside the
// file.
type LeftoverError struct {
	Err error
	// Left says which files stay and what they are.
	Left string
}

func (e *LeftoverError) Error() string { return fmt.Sprintf("%v (%s)", e.Err, e.Left) }

func (e *LeftoverError) Unwrap() error { return e.Err }

// leaving returns err, why an edit failed, with left added to what the edit
// leaves.
func leaving(err error, left string) error {
	if earlier, ok := errors.AsType[*LeftoverError](err); ok {
		return &LeftoverError{Err: earlier.Err, Left: earlier.Left + "; " + left}
	}
	return &LeftoverError{Err: err, Left: left}
}

// timeToWriteBack is how long Apply leaves a program that had the file open. It
// may be about to write back what it has read, and an edit that came between
// the two would cost one of them its change.
const timeToWriteBack = 100 * time.Millisecond

// A pace is how waitOut spreads its tries: it doubles the pause after each,
// from first to longest, until the pauses would come to more than budget.
type pace struct{ budget, first, longest time.Duration }

var (
	// readPace is for a file that a program keeps others from reading. A
	// check or a virus scan takes far less than the budget.
	readPace = pace{budget: 2 * time.Second, first: time.Millisecond, longest: 50 * time.Millisecond}
	// replacePace is for a file that a program has open.
	replacePace = pace{budget: 2 * time.Second, first: timeToWriteBack, longest: timeToWriteBack}
	// cleanUpPace is for the files of a failed edit, which a virus scanner may
	// be looking at just then.
	cleanUpPace = pace{budget: 100 * time.Millisecond, first: 10 * time.Millisecond, longest: 10 * time.Millisecond}
)

// errReadOnly is how replace says that Windows refuses to replace a file for
// its read-only attribute, which no wait changes.
var errReadOnly = errors.New("it is read-only; nothing was written to it, so clear its read-only attribute and try again")

// errNewTextHeld is how replace says that Windows refuses to rename the new
// file because a program has that one open.
var errNewTextHeld = errors.New("another program, such as a virus scanner, has the new text open")

// errUnknownFile is why madeFile.find cannot tell whether a file is Apply's.
var errUnknownFile = errors.New("it cannot be told from another file")

// ErrBrokenLink is why ReadWhenFree refuses a file whose name is a link to a
// file that is not there. Taking it for an absent file would let the write put
// a plain file where the link was, dropping the link, so the caller stops
// instead and the file the link reaches is left as it is.
var ErrBrokenLink = errors.New("it is a link to a file that is not there")

// rename is os.Rename. Tests replace it to make a rename fail.
var rename = os.Rename

// testHookBeforeRecheck, when set by a test, runs before each of Apply's tries
// to replace the file, just before it reads the file again.
var testHookBeforeRecheck func()

// testHookAfterBrokenLink, when set by a test, runs after ReadWhenFree finds a
// file to be a link to a missing target and before it reads once more, so a
// test can make the target appear in that window.
var testHookAfterBrokenLink func()

// ReadWhenFree reads the file at path. On Windows, where a program can keep
// others from reading a file that it has open, it waits up to two seconds for
// that to end. It then leaves that program a moment to write the file, which
// may be gone until then, and reads it again. Once ctx ends, it waits no longer
// and returns ErrInterrupted.
func ReadWhenFree(ctx context.Context, path string) ([]byte, error) {
	var data []byte
	refused := false
	read := func() (err error) {
		data, err = os.ReadFile(filepath.Clean(path))
		refused = refused || fsperm.Transient(err)
		return err
	}
	err := waitOut(ctx, readPace, read)
	if refused && (err == nil || errors.Is(err, fs.ErrNotExist)) {
		if err = pause(ctx, timeToWriteBack); err == nil {
			err = waitOut(ctx, readPace, read)
		}
	}
	switch {
	case err == nil:
		return data, nil
	case errors.Is(err, ErrInterrupted):
		return nil, fmt.Errorf("%s: %w", path, err)
	case errors.Is(err, fs.ErrNotExist):
		return readThroughLink(path, err)
	case fsperm.Transient(err):
		return nil, fmt.Errorf("read %s: another program may have it open, or you may not have the right to read it; "+
			"nothing was written to it, so close that program or correct the file's permissions, and try again: %w", path, err)
	default:
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
}

// readThroughLink decides, after a read found nothing at path, whether path is
// simply absent or is a link whose target is gone. A link left in place must
// not be taken for an absent file: the write would then put a plain file where
// the link was and drop it. The target may be brought back in the moment
// between the two looks, so it reads once more before it refuses.
func readThroughLink(path string, notExist error) ([]byte, error) {
	if _, err := os.Lstat(path); err != nil {
		// The name is not there either, so path is simply absent.
		return nil, fmt.Errorf("read %s: %w", path, notExist)
	}
	if testHookAfterBrokenLink != nil {
		testHookAfterBrokenLink()
	}
	if data, err := os.ReadFile(filepath.Clean(path)); err == nil {
		return data, nil
	}
	where := "the file it points to"
	if target, err := os.Readlink(path); err == nil && target != "" {
		where = target
	}
	return nil, fmt.Errorf("%s points to %s, which is not there, so nothing was written to it; "+
		"bring that file back or remove the link, and try again: %w", path, where, ErrBrokenLink)
}

// replace renames the file temp over the one at path once recheck, which
// reads that one, finds nothing changed.
//
// Windows refuses this while any program has the file at path open, however
// that program shares it, and says "access denied", as it does for a file
// that is read-only or that the user has no right to replace. So replace
// waits a while for a refusal to pass, unless the file is read-only, and an
// error at the end names both causes. A sharing violation is another matter:
// from the rename it means that a program has temp open, and from recheck
// that one keeps it from reading path. Whoever had the file open may have
// written to it, so recheck runs before every try, and what it finds changed
// is left alone.
func replace(ctx context.Context, temp, path string, recheck func() error) error {
	err := waitOut(ctx, replacePace, func() error {
		if testHookBeforeRecheck != nil {
			testHookBeforeRecheck()
		}
		if err := recheck(); err != nil {
			return err
		}
		err := rename(temp, path)
		switch {
		case !fsperm.Transient(err):
			return err
		case isReadOnly(path):
			return errReadOnly
		case errors.Is(err, fs.ErrPermission):
			return err
		default:
			// The other refusal that may pass is a sharing violation.
			return fmt.Errorf("%w in %s; nothing was written to %s, so try again once that program has let go of it: %w",
				errNewTextHeld, temp, path, err)
		}
	})
	switch {
	case err == nil, errors.Is(err, ErrChangedSincePlan):
		return err
	case errors.Is(err, ErrInterrupted):
		return fmt.Errorf("%s: %w", path, err)
	case fsperm.Transient(err) && !errors.Is(err, errNewTextHeld):
		return fmt.Errorf("replace %s: another program may have it open, or you may not have the right to replace it; "+
			"nothing was written to it, so close that program or correct the file's permissions, and try again: %w", path, err)
	default:
		return fmt.Errorf("replace %s: %w", path, err)
	}
}

// cleanUp runs remove, which removes a file of a failed edit, and tries again
// for a moment while a program has that file open. An interrupt does not end
// this, since the file may hold a secret.
func cleanUp(ctx context.Context, remove func() error) error {
	return waitOut(context.WithoutCancel(ctx), cleanUpPace, remove)
}

// waitOut runs op, and runs it again after a pause while Windows refuses it in
// a way that may pass (fsperm.Transient), until p's budget is spent. When ctx
// ends before or during a pause, waitOut returns ErrInterrupted at once. What
// counts against the budget is the pauses, not the time that op takes, so a
// slow computer gets as many tries as a fast one.
func waitOut(ctx context.Context, p pace, op func() error) error {
	delay, paused := p.first, time.Duration(0)
	for {
		err := op()
		if !fsperm.Transient(err) || paused+delay > p.budget {
			return err
		}
		if err := pause(ctx, delay); err != nil {
			return err
		}
		paused += delay
		delay = min(2*delay, p.longest)
	}
}

// pause waits for d, or returns ErrInterrupted once ctx ends.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ErrInterrupted
	case <-time.After(d):
		return nil
	}
}

// isReadOnly reports whether the file at path has no permission to write to
// it for its owner, which on Windows is its read-only attribute.
func isReadOnly(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().Perm()&0o200 == 0
}

// madeFile is a file that Apply has made.
type madeFile struct {
	path string
	// real is path without the links above it, where the file still is once
	// one of them leads elsewhere.
	real string
	// info tells it from another file that has its name later.
	info fs.FileInfo
}

// find returns the path that leads to the file, or "" when it is no longer
// where Apply made it: whatever has its name then is not Apply's.
func (f madeFile) find() (string, error) {
	var failed error
	for _, path := range []string{f.path, f.real} {
		there, err := os.Lstat(path)
		switch {
		case err == nil && os.SameFile(there, f.info):
			return path, nil
		case err == nil && !os.SameFile(there, there):
			// Windows does not let the user open it, so nothing tells whose
			// it is.
			failed = errUnknownFile
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			failed = err
		}
	}
	return "", failed
}

// where returns the path to name the file by, or "" when it is no longer
// where Apply made it.
func (f madeFile) where() string {
	path, err := f.find()
	if err != nil {
		return f.path
	}
	return path
}

// remove deletes the file, if it is still where Apply made it.
func (f madeFile) remove() error {
	path, err := f.find()
	if path == "" {
		return err
	}
	return os.Remove(path)
}
