package fileedit_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

const (
	shareAll = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	// letGoAfter is how long the programs in these tests keep a file open
	// when they let go of it: longer than several tries take, and far less
	// than Apply waits.
	letGoAfter = 350 * time.Millisecond
	// noticedWithin is how soon after that Apply must see it.
	noticedWithin = 100 * time.Millisecond
	// timeToWriteBack is what a program gets that kept Apply from reading.
	timeToWriteBack = 100 * time.Millisecond
	// longestWait is the most that Apply may wait for one file.
	longestWait = 2 * time.Second
	// scannedFor is how long a virus scanner in these tests looks at a file
	// that Apply has just made.
	scannedFor = 75 * time.Millisecond
	// cleanedWithin is the most that a failed edit may add to its wait to
	// remove its two files.
	cleanedWithin = 200 * time.Millisecond
)

// hold opens path as another program does that asks for access and lets
// others open the file as share says. The end of the test closes it if the
// test does not.
func hold(t *testing.T, path string, access, share uint32) *os.File {
	t.Helper()

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("hold %s: %v", path, err)
	}
	file := os.NewFile(uintptr(handle), path)
	t.Cleanup(func() { _ = file.Close() })
	return file
}

// Windows refuses to replace a file while any program has it open, whatever
// that program does with it and however it shares it. One that shares it with
// nobody, or that is itself renaming it, keeps Apply from reading it as well.
func TestApply_WaitsUntilTheFileIsLetGo(t *testing.T) {
	for _, tc := range []struct {
		name          string
		access, share uint32
		unreadable    bool
	}{
		{name: "a look at its attributes", access: windows.FILE_READ_ATTRIBUTES, share: shareAll},
		{name: "a reader that shares it with all", access: windows.GENERIC_READ, share: shareAll},
		{name: "a reader that shares it but for deletion", access: windows.GENERIC_READ, share: windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE},
		{name: "a reader that shares it with nobody", access: windows.GENERIC_READ, unreadable: true},
		{name: "a writer that lets others read", access: windows.GENERIC_WRITE, share: windows.FILE_SHARE_READ},
		{name: "a rename that ends", access: windows.DELETE, share: shareAll, unreadable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			original, out := []byte(`{"model": "opus"}`), []byte(`{}`)
			filetest.Write(t, path, original)
			holder := hold(t, path, tc.access, tc.share)

			var backup string
			var err error
			waited := deadlinetest.Waited(t, func() {
				time.AfterFunc(letGoAfter, func() { _ = holder.Close() })
				backup, err = fileedit.Apply(context.Background(), path, original, out, applyTime)
			})
			if err != nil {
				t.Fatalf("Apply gave up after %v on a file held for %v: %v", waited, letGoAfter, err)
			}

			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %s, want %s", backup, want)
			}
			if got := filetest.Read(t, backup); !bytes.Equal(got, original) {
				t.Errorf("the backup holds %s, want the original settings", got)
			}
			if got := filetest.Read(t, path); !bytes.Equal(got, out) {
				t.Errorf("the file holds %s, want the new settings", got)
			}
			if got, want := filetest.Names(t, dir), []string{"settings.json", "settings.json" + backupSuffix}; !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q and no temporary files", got, want)
			}
			longest := letGoAfter + noticedWithin
			if tc.unreadable {
				longest += timeToWriteBack
			}
			if waited > longest {
				t.Errorf("Apply waited %v for a file let go after %v, want no more than %v", waited, letGoAfter, longest)
			}
		})
	}
}

// A program can open the file once Apply has read it, so the last look before
// the rename waits as well.
func TestApply_WaitsToLookAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original, out := []byte(`{"model": "opus"}`), []byte(`{}`)
	filetest.Write(t, path, original)

	var err error
	deadlinetest.Waited(t, func() {
		held := false
		fileedit.SetBeforeRecheck(t, func() {
			if held {
				return
			}
			held = true
			holder := hold(t, path, windows.GENERIC_READ, 0)
			time.AfterFunc(letGoAfter, func() { _ = holder.Close() })
		})
		_, err = fileedit.Apply(context.Background(), path, original, out, applyTime)
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if got := filetest.Read(t, path); !bytes.Equal(got, out) {
		t.Errorf("the file holds %s, want the new settings", got)
	}
}

// A computer that stalls holds up whoever has the file open as well, so the
// stall is no part of the wait: Apply still waits for the file after it.
func TestApply_AStallIsNotTimeSpentWaiting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	holder := hold(t, path, windows.GENERIC_READ, shareAll)

	var err error
	deadlinetest.Waited(t, func() {
		stalled := false
		fileedit.SetBeforeRecheck(t, func() {
			if stalled {
				return
			}
			stalled = true
			time.Sleep(2 * longestWait)
			time.AfterFunc(letGoAfter, func() { _ = holder.Close() })
		})
		_, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
	})
	if err != nil {
		t.Errorf("Apply gave up on a file let go %v after the stall: %v", letGoAfter, err)
	}
}

// A virus scanner opens the file that Apply has just written, too, and one
// that does not share it for deletion keeps it from being renamed.
func TestApply_WaitsUntilTheNewFileIsLetGo(t *testing.T) {
	for name, original := range map[string][]byte{
		"over a file":         []byte(`{"model": "opus"}`),
		"where there is none": nil,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			out := []byte(`{}`)
			if original != nil {
				filetest.Write(t, path, original)
			}

			var err error
			deadlinetest.Waited(t, func() {
				held := false
				fileedit.SetBeforeRecheck(t, func() {
					if held {
						return
					}
					held = true
					scanner := hold(t, onlyTemporary(t, dir), windows.GENERIC_READ, windows.FILE_SHARE_READ)
					time.AfterFunc(letGoAfter, func() { _ = scanner.Close() })
				})
				_, err = fileedit.Apply(context.Background(), path, original, out, applyTime)
			})
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}

			if got := filetest.Read(t, path); !bytes.Equal(got, out) {
				t.Errorf("the file holds %s, want the new settings", got)
			}
		})
	}
}

// onlyTemporary returns the path of the one temporary file in dir.
func onlyTemporary(t *testing.T, dir string) string {
	t.Helper()

	found, err := filepath.Glob(filepath.Join(dir, ".settings.json.loadline-*.tmp"))
	if err != nil || len(found) != 1 {
		t.Fatalf("temporary files = %q, %v; want one", found, err)
	}
	return found[0]
}

// Windows gives the same answer for a file that a program keeps open and for
// one that the user has no right to replace, so the error names both. Such an
// edit leaves nothing behind, neither its backup nor its new file.
func TestApply_GivesUpOnAFileItMayNotReplace(t *testing.T) {
	for name, keep := range map[string]func(t *testing.T, path string){
		"never let go": func(t *testing.T, path string) {
			t.Helper()
			hold(t, path, windows.GENERIC_READ, shareAll)
		},
		"no right to replace it": func(t *testing.T, path string) {
			t.Helper()
			sid := fspermtest.UserSID(t)
			dir := filepath.Dir(path)
			t.Cleanup(func() {
				fspermtest.SetAccessList(t, dir, fmt.Sprintf("D:P(A;OICI;FA;;;%s)", sid))
				fspermtest.SetAccessList(t, path, fmt.Sprintf("D:P(A;;FA;;;%s)", sid))
			})
			// Everything but deletion, of the file and of what the folder holds.
			fspermtest.SetAccessList(t, path, fmt.Sprintf("D:P(A;;0x12019f;;;%s)", sid))
			fspermtest.SetAccessList(t, dir, fmt.Sprintf("D:P(A;;0x1201bf;;;%s)", sid))
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := pathtest.RealTempDir(t)
			path := filepath.Join(dir, "settings.json")
			original := []byte(`{"model": "opus"}`)
			filetest.Write(t, path, original)
			keep(t, path)

			var backup string
			var err error
			waited := deadlinetest.Waited(t, func() { backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime) })

			if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				t.Fatalf("Apply = %v, want Windows' refusal", err)
			}
			want := "replace " + path + ": another program may have it open, or you may not have the right to replace it; " +
				"nothing was written to it, so close that program or correct the file's permissions, and try again: "
			if !strings.HasPrefix(err.Error(), want) {
				t.Errorf("Apply = %q, want it to begin with %q", err, want)
			}
			if waited < longestWait-noticedWithin || waited > longestWait {
				t.Errorf("Apply waited %v before it gave up, want nearly %v and no more", waited, longestWait)
			}
			if backup != "" {
				t.Errorf("backup = %q, want none for a file that is as it was", backup)
			}
			if got := filetest.Read(t, path); !bytes.Equal(got, original) {
				t.Errorf("the file holds %s, want it as it was", got)
			}
			if got := filetest.Names(t, dir); !slices.Equal(got, []string{"settings.json"}) {
				t.Errorf("dir holds %q, want no backup and no temporary file left", got)
			}
		})
	}
}

// Whoever has the file open may be about to write to it. Apply looks at the
// file before every try, so it leaves what they wrote alone, and stops there.
// Its backup is then the only copy of what the file held.
func TestApply_StopsWhenTheFileChangesBetweenTwoTries(t *testing.T) {
	original, edited := []byte(`{"model": "opus"}`), []byte(`{"model": "sonnet"}`)
	for _, tc := range []struct {
		name          string
		access, share uint32
		// save is what the program does with the file before it closes it.
		save func(path string, file *os.File) error
		want []byte // nil for no file
	}{
		{
			name:   "an editor that lets others read",
			access: windows.GENERIC_WRITE, share: windows.FILE_SHARE_READ,
			save: func(_ string, file *os.File) error { _, err := file.Write(edited); return err },
			want: edited,
		},
		{
			name:   "an editor that shares it with nobody",
			access: windows.GENERIC_WRITE,
			save:   func(_ string, file *os.File) error { _, err := file.Write(edited); return err },
			want:   edited,
		},
		{
			name:   "an editor that has only emptied it",
			access: windows.GENERIC_WRITE, share: windows.FILE_SHARE_READ,
			save: func(_ string, file *os.File) error { return file.Truncate(0) },
			want: []byte{},
		},
		{
			name:   "a program that removes it",
			access: windows.GENERIC_READ, share: shareAll,
			save: func(path string, _ *os.File) error { return os.Remove(path) },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			filetest.Write(t, path, original)

			var backup string
			var err, saveErr error
			waited := deadlinetest.Waited(t, func() {
				held := false
				fileedit.SetBeforeRecheck(t, func() {
					if held {
						return
					}
					held = true
					editor := hold(t, path, tc.access, tc.share)
					time.AfterFunc(letGoAfter, func() {
						saveErr = errors.Join(tc.save(path, editor), editor.Close())
					})
				})
				backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
			})
			if saveErr != nil {
				t.Fatalf("the other program could not save: %v", saveErr)
			}

			if !errors.Is(err, fileedit.ErrChangedSincePlan) {
				t.Fatalf("Apply = %v, want ErrChangedSincePlan", err)
			}
			if want := path + ": the file changed after it was read (what it held before is kept in " + path + backupSuffix + ")"; err.Error() != want {
				t.Errorf("Apply = %q, want %q", err, want)
			}
			if waited < letGoAfter || waited > letGoAfter+noticedWithin {
				t.Errorf("Apply waited %v, want it to end once the file had changed after %v", waited, letGoAfter)
			}
			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %q, want %q", backup, want)
			}
			if got := filetest.Read(t, path+backupSuffix); !bytes.Equal(got, original) {
				t.Errorf("the backup holds %s, want the original settings", got)
			}
			want := []string{"settings.json", "settings.json" + backupSuffix}
			if tc.want == nil {
				want = want[1:]
			} else if got := filetest.Read(t, path); !bytes.Equal(got, tc.want) {
				t.Errorf("the file holds %q, want the other program's %q", got, tc.want)
			}
			if got := filetest.Names(t, dir); !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q", got, want)
			}
		})
	}
}

// A file that cannot be read once the tries are over may hold anything, so the
// backup stays and the error says where.
func TestApply_KeepsTheBackupOfAFileItCannotReadAgain(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)

	var backup string
	var err error
	waited := deadlinetest.Waited(t, func() {
		held := false
		fileedit.SetBeforeRecheck(t, func() {
			if !held {
				held = true
				hold(t, path, windows.GENERIC_READ, 0)
			}
		})
		backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
	})

	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("Apply = %v, want the sharing violation", err)
	}
	begins := "replace " + path + ": another program may have it open, or you may not have the right to replace it; " +
		"nothing was written to it, so close that program or correct the file's permissions, and try again: "
	ends := " (what it held before is kept in " + path + backupSuffix + ")"
	if !strings.HasPrefix(err.Error(), begins) || !strings.HasSuffix(err.Error(), ends) {
		t.Errorf("Apply = %q, want it to begin with %q and to end with %q", err, begins, ends)
	}
	if waited > longestWait+cleanedWithin {
		t.Errorf("Apply waited %v, want no more than %v", waited, longestWait+cleanedWithin)
	}
	if want := path + backupSuffix; backup != want {
		t.Fatalf("backup = %q, want %q", backup, want)
	}
	if got := filetest.Read(t, backup); !bytes.Equal(got, original) {
		t.Errorf("the backup holds %s, want the original settings", got)
	}
}

// mayNotOpen leaves the user only the right to change who may open the file at
// path, until the test ends. The folder still shows that it is there.
func mayNotOpen(t *testing.T, path string) {
	t.Helper()

	sid := fspermtest.UserSID(t)
	fspermtest.SetAccessList(t, path, fmt.Sprintf("D:P(A;;WDRC;;;%s)", sid))
	t.Cleanup(func() { fspermtest.SetAccessList(t, path, fmt.Sprintf("D:P(A;;FA;;;%s)", sid)) })
}

// A backup that Apply cannot remove from beside a file that is as it was may
// hold a secret, so the error names it, and says that it can go.
func TestApply_NamesABackupItCannotRemove(t *testing.T) {
	for name, keep := range map[string]func(t *testing.T, path string){
		"a virus scanner has it open": func(t *testing.T, path string) {
			t.Helper()
			hold(t, path+backupSuffix, windows.GENERIC_READ, windows.FILE_SHARE_READ)
		},
		"no right even to look at it": func(t *testing.T, path string) {
			t.Helper()
			sid := fspermtest.UserSID(t)
			dir := filepath.Dir(path)
			t.Cleanup(func() {
				fspermtest.SetAccessList(t, dir, fmt.Sprintf("D:P(A;OICI;FA;;;%s)", sid))
				fspermtest.SetAccessList(t, path+backupSuffix, fmt.Sprintf("D:P(A;;FA;;;%s)", sid))
			})
			// Of the backup only the right to change this list, and of the
			// folder everything but to list it and to delete what it holds.
			fspermtest.SetAccessList(t, path+backupSuffix, fmt.Sprintf("D:P(A;;WDRC;;;%s)", sid))
			fspermtest.SetAccessList(t, dir, fmt.Sprintf("D:P(A;;0x1f01be;;;%[1]s)(A;OICIIO;FA;;;%[1]s)", sid))
		},
		"no right to open it": func(t *testing.T, path string) {
			t.Helper()
			mayNotOpen(t, path+backupSuffix)
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(pathtest.RealTempDir(t), "settings.json")
			original := []byte(`{"model": "opus"}`)
			filetest.Write(t, path, original)
			fileedit.SetRename(t, func(string, string) error {
				keep(t, path)
				return errNoRename
			})

			var backup string
			var err error
			deadlinetest.Waited(t, func() {
				backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
			})

			want := "replace " + path + ": the disk is full (its backup " + path + backupSuffix +
				" could not be removed; the file is as it was, so you can delete the backup)"
			if !errors.Is(err, errNoRename) || err.Error() != want {
				t.Errorf("Apply = %v, want %s", err, want)
			}
			if want := path + backupSuffix; backup != want {
				t.Errorf("backup = %q, want %q", backup, want)
			}
		})
	}
}

// Windows refuses to replace a read-only file however long one waits, so
// Apply says so at once and leaves the file read-only.
func TestApply_DoesNotWaitForAReadOnlyFile(t *testing.T) {
	dir := pathtest.RealTempDir(t)
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	if err := os.Chmod(path, 0o400); err != nil {
		t.Fatal(err)
	}

	var backup string
	var err error
	waited := deadlinetest.Waited(t, func() { backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime) })

	want := "replace " + path + ": it is read-only; nothing was written to it, so clear its read-only attribute and try again"
	if err == nil || err.Error() != want {
		t.Errorf("Apply = %v, want %s", err, want)
	}
	if waited != 0 {
		t.Errorf("Apply waited %v for a file that stays read-only", waited)
	}
	if backup != "" {
		t.Errorf("backup = %q, want none for a file that is as it was", backup)
	}
	if got := filetest.Read(t, path); !bytes.Equal(got, original) {
		t.Errorf("the file holds %s, want it as it was", got)
	}
	if got := filetest.Names(t, dir); !slices.Equal(got, []string{"settings.json"}) {
		t.Errorf("dir holds %q, want no backup and no temporary file left", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o200 != 0 {
		t.Error("the file can be written to now, want it left read-only")
	}
}

// A program that had the file open to read it may be about to write it back,
// and an edit made between the two would cost one of them its change. So the
// next try leaves it the time to write, however many came before.
func TestApply_LeavesAReaderTimeToWriteTheFileBack(t *testing.T) {
	for _, tries := range []int{1, 2, 6} {
		t.Run(fmt.Sprintf("after %d refused", tries), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			original, theirs := []byte(`{"model": "opus"}`), []byte(`{"model": "sonnet"}`)
			filetest.Write(t, path, original)
			reader := hold(t, path, windows.GENERIC_READ, shareAll)

			var err, writeErr error
			deadlinetest.Waited(t, func() {
				tried := 0
				fileedit.SetBeforeRecheck(t, func() {
					if tried++; tried != tries {
						return
					}
					time.AfterFunc(5*time.Millisecond, func() { _ = reader.Close() })
					time.AfterFunc(90*time.Millisecond, func() { writeErr = os.WriteFile(path, theirs, 0o600) })
				})
				_, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
				time.Sleep(time.Second)
			})
			if writeErr != nil {
				t.Fatalf("the other program could not write: %v", writeErr)
			}

			if !errors.Is(err, fileedit.ErrChangedSincePlan) {
				t.Errorf("Apply = %v, want ErrChangedSincePlan", err)
			}
			if got := filetest.Read(t, path); !bytes.Equal(got, theirs) {
				t.Errorf("the file holds %s, want what the other program wrote", got)
			}
		})
	}
}

// Whoever presses Ctrl+C while an edit waits wants it to end there: soon, with
// the file as it was and nothing left beside it, also when a scanner still
// looks at what it leaves.
func TestApply_AnInterruptEndsTheWait(t *testing.T) {
	for _, tc := range []struct {
		name string
		// hold opens what Apply then waits for, in dir, just before it looks at
		// the file at path, or before it starts.
		early bool
		hold  func(t *testing.T, dir, path string)
	}{
		{name: "for its first read", early: true, hold: func(t *testing.T, _, path string) {
			t.Helper()
			releaseAfter(hold(t, path, windows.GENERIC_READ, 0), longestWait/2)
		}},
		{name: "to replace the file", early: true, hold: func(t *testing.T, _, path string) {
			t.Helper()
			releaseAfter(hold(t, path, windows.GENERIC_READ, shareAll), longestWait/2)
		}},
		{name: "for the new file", hold: func(t *testing.T, dir, _ string) {
			t.Helper()
			releaseAfter(hold(t, onlyTemporary(t, dir), windows.GENERIC_READ, windows.FILE_SHARE_READ), letGoAfter+scannedFor)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := pathtest.RealTempDir(t)
			path := filepath.Join(dir, "settings.json")
			original := []byte(`{"model": "opus"}`)
			filetest.Write(t, path, original)

			var backup string
			var err error
			var waited time.Duration
			deadlinetest.Waited(t, func() {
				ctx, interrupt := context.WithCancel(context.Background())
				defer interrupt()
				time.AfterFunc(letGoAfter, interrupt)
				held := tc.early
				if held {
					tc.hold(t, dir, path)
				}
				fileedit.SetBeforeRecheck(t, func() {
					if !held {
						held = true
						tc.hold(t, dir, path)
					}
				})
				start := time.Now()
				backup, err = fileedit.Apply(ctx, path, original, []byte(`{}`), applyTime)
				waited = time.Since(start)
				time.Sleep(longestWait)
			})

			if want := path + ": interrupted while it waited for another program to let go of the file; nothing was written to it"; !errors.Is(err, fileedit.ErrInterrupted) || err.Error() != want {
				t.Errorf("Apply = %v, want %s", err, want)
			}
			if waited < letGoAfter || waited > letGoAfter+cleanedWithin {
				t.Errorf("Apply ended after %v, want it to end soon after the interrupt at %v", waited, letGoAfter)
			}
			if backup != "" {
				t.Errorf("backup = %q, want none for a file that is as it was", backup)
			}
			if got := filetest.Read(t, path); !bytes.Equal(got, original) {
				t.Errorf("the file holds %s, want it as it was", got)
			}
			if got := filetest.Names(t, dir); !slices.Equal(got, []string{"settings.json"}) {
				t.Errorf("dir holds %q, want no backup and no temporary file left", got)
			}
		})
	}
}

// releaseAfter closes file once d has passed.
func releaseAfter(file *os.File, d time.Duration) {
	time.AfterFunc(d, func() { _ = file.Close() })
}

// An interrupt that came first ends the edit at the first pause, so nothing
// waits at all.
func TestApply_DoesNotStartToWaitAfterAnInterrupt(t *testing.T) {
	for name, share := range map[string]uint32{"for its first read": 0, "to replace the file": shareAll} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			original := []byte(`{"model": "opus"}`)
			filetest.Write(t, path, original)
			hold(t, path, windows.GENERIC_READ, share)
			ctx, interrupt := context.WithCancel(context.Background())
			interrupt()

			var err error
			waited := deadlinetest.Waited(t, func() { _, err = fileedit.Apply(ctx, path, original, []byte(`{}`), applyTime) })

			if !errors.Is(err, fileedit.ErrInterrupted) {
				t.Errorf("Apply = %v, want ErrInterrupted", err)
			}
			if waited != 0 {
				t.Errorf("Apply waited %v after the interrupt", waited)
			}
		})
	}
}

// Apply reads the file that way first, and so does whoever plans the edit.
func TestReadWhenFree_WaitsUntilTheFileIsLetGo(t *testing.T) {
	for name, access := range map[string]uint32{
		"a reader that shares it with nobody": windows.GENERIC_READ,
		"a rename that ends":                  windows.DELETE,
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			original := []byte(`{"model": "opus"}`)
			filetest.Write(t, path, original)
			share := uint32(0)
			if access == windows.DELETE {
				share = shareAll
			}
			holder := hold(t, path, access, share)

			var got []byte
			var err error
			waited := deadlinetest.Waited(t, func() {
				releaseAfter(holder, 20*time.Millisecond)
				got, err = fileedit.ReadWhenFree(context.Background(), path)
			})

			if err != nil || !bytes.Equal(got, original) {
				t.Errorf("ReadWhenFree = %q, %v; want what the file holds", got, err)
			}
			if waited > 150*time.Millisecond {
				t.Errorf("ReadWhenFree waited %v for a file let go after 20 ms", waited)
			}
		})
	}
}

// A program that kept others from reading the file may be about to write it
// back, too, and an edit follows a read within milliseconds. So the read is of
// what that program has written, even if it still writes when its time is up.
func TestReadWhenFree_LeavesAReaderTimeToWriteTheFileBack(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	theirs := []byte(`{"model": "sonnet"}`)
	filetest.Write(t, path, []byte(`{"model": "opus"}`))
	reader := hold(t, path, windows.GENERIC_READ, 0)

	var got []byte
	var err, writeErr error
	deadlinetest.Waited(t, func() {
		releaseAfter(reader, letGoAfter)
		time.AfterFunc(letGoAfter+85*time.Millisecond, func() {
			writer := hold(t, path, windows.GENERIC_WRITE, 0)
			time.AfterFunc(scannedFor, func() {
				_, err := writer.Write(theirs)
				writeErr = errors.Join(err, writer.Close())
			})
		})
		got, err = fileedit.ReadWhenFree(context.Background(), path)
	})
	if writeErr != nil {
		t.Fatalf("the other program could not write: %v", writeErr)
	}

	if err != nil || !bytes.Equal(got, theirs) {
		t.Errorf("ReadWhenFree = %q, %v; want what the other program wrote", got, err)
	}
}

// A program that moves its old file aside before it writes the new one leaves
// none for a moment. Read just then, the settings would seem never to have
// been there.
func TestReadWhenFree_WaitsForAFileMovedAsideToBeWrittenAnew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	theirs := []byte(`{"model": "sonnet"}`)
	filetest.Write(t, path, []byte(`{"model": "opus"}`))
	reader := hold(t, path, windows.GENERIC_READ, 0)

	var got []byte
	var err, moveErr, writeErr error
	deadlinetest.Waited(t, func() {
		time.AfterFunc(20*time.Millisecond, func() {
			moveErr = errors.Join(reader.Close(), os.Rename(path, path+".old"))
		})
		time.AfterFunc(60*time.Millisecond, func() { writeErr = os.WriteFile(path, theirs, 0o600) })
		got, err = fileedit.ReadWhenFree(context.Background(), path)
	})
	if err := errors.Join(moveErr, writeErr); err != nil {
		t.Fatalf("the other program could not save: %v", err)
	}

	if err != nil || !bytes.Equal(got, theirs) {
		t.Errorf("ReadWhenFree = %q, %v; want what the other program wrote", got, err)
	}
}

// Only a read that was refused makes ReadWhenFree wait, not a file that is
// free or not there.
func TestReadWhenFree_DoesNotWaitWhereNoProgramHoldsTheFile(t *testing.T) {
	dir := t.TempDir()
	free := filepath.Join(dir, "settings.json")
	filetest.Write(t, free, []byte(`{}`))
	for name, path := range map[string]string{"a free file": free, "no file": filepath.Join(dir, "none.json")} {
		waited := deadlinetest.Waited(t, func() {
			if _, err := fileedit.ReadWhenFree(context.Background(), path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s: %v", name, err)
			}
		})
		if waited != 0 {
			t.Errorf("%s: ReadWhenFree waited %v", name, waited)
		}
	}
}

// An interrupt ends that wait for the other program's write as well.
func TestReadWhenFree_AnInterruptEndsTheTimeItLeavesAReader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	filetest.Write(t, path, []byte(`{"model": "opus"}`))
	reader := hold(t, path, windows.GENERIC_READ, 0)

	var err error
	waited := deadlinetest.Waited(t, func() {
		ctx, interrupt := context.WithCancel(context.Background())
		defer interrupt()
		releaseAfter(reader, 20*time.Millisecond)
		time.AfterFunc(60*time.Millisecond, interrupt)
		_, err = fileedit.ReadWhenFree(ctx, path)
	})

	if !errors.Is(err, fileedit.ErrInterrupted) || waited != 60*time.Millisecond {
		t.Errorf("ReadWhenFree = %v after %v, want ErrInterrupted at once after 60 ms", err, waited)
	}
}

// Nothing has been written when the first read fails, and the error says so
// and what to do.
func TestReadWhenFree_SaysWhatToDoAboutAFileItMayNotRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	hold(t, path, windows.GENERIC_READ, 0)
	for name, read := range map[string]func() error{
		"ReadWhenFree": func() error {
			_, err := fileedit.ReadWhenFree(context.Background(), path)
			return err
		},
		"Apply": func() error {
			_, err := fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			var err error
			waited := deadlinetest.Waited(t, func() { err = read() })

			want := "read " + path + ": another program may have it open, or you may not have the right to read it; " +
				"nothing was written to it, so close that program or correct the file's permissions, and try again: "
			if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("%s = %v, want it to begin with %q", name, err, want)
			}
			if waited < longestWait-noticedWithin || waited > longestWait {
				t.Errorf("%s waited %v before it gave up, want nearly %v and no more", name, waited, longestWait)
			}
		})
	}
}

// A virus scanner looks at a new file as soon as it is there, for a moment,
// which may be just when the edit fails and wants to remove it.
func TestApply_RemovesItsFilesOnceAScannerHasLookedAtThem(t *testing.T) {
	for _, tc := range []struct {
		name string
		// fail makes the edit of the file at path fail at once.
		fail func(t *testing.T, path string)
		want []string
	}{
		{
			name: "the file is read-only",
			fail: func(t *testing.T, path string) {
				t.Helper()
				if err := os.Chmod(path, 0o400); err != nil {
					t.Error(err)
				}
			},
			want: []string{"settings.json"},
		},
		{
			name: "the file has changed",
			fail: func(t *testing.T, path string) {
				t.Helper()
				filetest.Write(t, path, []byte(`{"model": "sonnet"}`))
			},
			want: []string{"settings.json", "settings.json" + backupSuffix},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "settings.json")
			original := []byte(`{"model": "opus"}`)
			filetest.Write(t, path, original)

			var err error
			waited := deadlinetest.Waited(t, func() {
				fileedit.SetBeforeRecheck(t, func() {
					for _, made := range []string{onlyTemporary(t, dir), path + backupSuffix} {
						releaseAfter(hold(t, made, windows.GENERIC_READ, windows.FILE_SHARE_READ), scannedFor)
					}
					tc.fail(t, path)
				})
				_, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
			})

			if err == nil {
				t.Fatal("Apply wrote the file")
			}
			if strings.Contains(err.Error(), "could not be removed") {
				t.Errorf("Apply = %q, which names a file that is gone", err)
			}
			if got := filetest.Names(t, dir); !slices.Equal(got, tc.want) {
				t.Errorf("dir holds %q, want %q", got, tc.want)
			}
			if waited > cleanedWithin {
				t.Errorf("Apply took %v to clean up, want no more than %v", waited, cleanedWithin)
			}
		})
	}
}

// The new file holds the whole new text and any secret in it. When a program
// never lets go of it, the error blames that file, not the one that Apply was
// to replace, and says that it stays.
func TestApply_NamesANewFileItCannotRemove(t *testing.T) {
	for name, original := range map[string][]byte{
		"over a file":         []byte(`{"model": "opus"}`),
		"where there is none": nil,
	} {
		t.Run(name, func(t *testing.T) {
			dir := pathtest.RealTempDir(t)
			path := filepath.Join(dir, "settings.json")
			want := []string{}
			if original != nil {
				filetest.Write(t, path, original)
				want = append(want, "settings.json")
			}

			var temp, backup string
			var err error
			waited := deadlinetest.Waited(t, func() {
				fileedit.SetBeforeRecheck(t, func() {
					if temp == "" {
						temp = onlyTemporary(t, dir)
						hold(t, temp, windows.GENERIC_READ, windows.FILE_SHARE_READ)
					}
				})
				backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
			})

			begins := "replace " + path + ": another program, such as a virus scanner, has the new text open in " + temp +
				"; nothing was written to " + path + ", so try again once that program has let go of it: "
			ends := " (the text that was to replace it is still in " + temp + ", which could not be removed; delete that file, as it may hold a secret)"
			if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) || !strings.HasPrefix(err.Error(), begins) || !strings.HasSuffix(err.Error(), ends) {
				t.Errorf("Apply = %v, want it to begin with %q and to end with %q", err, begins, ends)
			}
			if waited > longestWait+cleanedWithin {
				t.Errorf("Apply waited %v, want no more than %v", waited, longestWait+cleanedWithin)
			}
			if backup != "" {
				t.Errorf("backup = %q, want none for a file that is as it was", backup)
			}
			want = slices.Insert(want, 0, filepath.Base(temp))
			if got := filetest.Names(t, dir); !slices.Equal(got, want) {
				t.Errorf("dir holds %q, want %q", got, want)
			}
		})
	}
}

// Apply cannot tell whether a file that it may not open is the one it made, so
// it leaves that one and names it.
func TestApply_NamesANewFileItMayNotOpen(t *testing.T) {
	dir := pathtest.RealTempDir(t)
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	var temp string
	fileedit.SetRename(t, func(from, _ string) error {
		temp = from
		mayNotOpen(t, temp)
		return errNoRename
	})

	var err error
	deadlinetest.Waited(t, func() { _, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime) })

	want := "replace " + path + ": the disk is full (the text that was to replace it is still in " + temp +
		", which could not be removed; delete that file, as it may hold a secret)"
	if !errors.Is(err, errNoRename) || err.Error() != want {
		t.Errorf("Apply = %v, want %s", err, want)
	}
	if got, want := filetest.Names(t, dir), []string{filepath.Base(temp), "settings.json"}; !slices.Equal(got, want) {
		t.Errorf("dir holds %q, want %q", got, want)
	}
}

// A new file that stays beside one that changed is named together with the
// backup of what that one held.
func TestApply_NamesBothFilesThatStay(t *testing.T) {
	dir := pathtest.RealTempDir(t)
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)

	var temp, backup string
	var err error
	deadlinetest.Waited(t, func() {
		fileedit.SetBeforeRecheck(t, func() {
			temp = onlyTemporary(t, dir)
			hold(t, temp, windows.GENERIC_READ, windows.FILE_SHARE_READ)
			filetest.Write(t, path, []byte(`{"model": "sonnet"}`))
		})
		backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
	})

	want := path + ": the file changed after it was read (the text that was to replace it is still in " + temp +
		", which could not be removed; delete that file, as it may hold a secret; what it held before is kept in " + path + backupSuffix + ")"
	if !errors.Is(err, fileedit.ErrChangedSincePlan) || err.Error() != want {
		t.Errorf("Apply = %v, want %s", err, want)
	}
	if want := path + backupSuffix; backup != want {
		t.Errorf("backup = %q, want %q", backup, want)
	}
}

// A settings file reached through a junction is the real file to another
// program, so Apply names the real path where it acts on the file (the replace
// error) and the path it was given where it speaks of that file to the person
// (the backup it names and returns). This pins the two spellings, which a
// temporary folder of one spelling cannot tell apart.
func TestApply_NamesTheRealFileButTheGivenBackupThroughAJunction(t *testing.T) {
	root := pathtest.RealTempDir(t)
	realDir := filepath.Join(root, "real")
	link := filepath.Join(root, "link")
	if err := os.Mkdir(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.Junction(t, link, realDir)
	given := filepath.Join(link, "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, given, original)
	fileedit.SetRename(t, func(string, string) error {
		filetest.Write(t, given, []byte(`{"model": "sonnet"}`))
		return errNoRename
	})

	backup, err := fileedit.Apply(context.Background(), given, original, []byte(`{}`), applyTime)

	resolved := filepath.Join(realDir, "settings.json")
	if resolved == given {
		t.Fatalf("the junction did not change the spelling: %s", resolved)
	}
	want := "replace " + resolved + ": the disk is full (what it held before is kept in " + given + backupSuffix + ")"
	if !errors.Is(err, errNoRename) || err.Error() != want {
		t.Errorf("Apply = %q,\nwant %q", err, want)
	}
	if backup != given+backupSuffix {
		t.Errorf("backup = %q, want it named by the given path %q", backup, given+backupSuffix)
	}
	if got := filetest.Read(t, backup); !bytes.Equal(got, original) {
		t.Errorf("the backup holds %s, want the original settings", got)
	}
}

// A dotfiles tool can point the config folder, or the settings file itself,
// elsewhere while Apply waits. The edit was planned for the settings that the
// path led to then, so neither those nor the others are written, even if both
// hold the same. The backup is named by where it is now.
func TestApply_StopsWhenThePathLeadsElsewhere(t *testing.T) {
	original := []byte(`{"model": "opus"}`)
	folders := func(t *testing.T) (root, before, after string) {
		t.Helper()
		root = pathtest.RealTempDir(t)
		before, after = filepath.Join(root, "before"), filepath.Join(root, "after")
		for _, dir := range []string{before, after} {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			filetest.Write(t, filepath.Join(dir, "settings.json"), original)
		}
		return root, before, after
	}
	assertStopped := func(t *testing.T, path, wantBackup, backup string, err error, untouched ...string) {
		t.Helper()
		want := path + ": the file changed after it was read (what it held before is kept in " + wantBackup + ")"
		if !errors.Is(err, fileedit.ErrChangedSincePlan) || err.Error() != want {
			t.Errorf("Apply = %v, want %s", err, want)
		}
		if backup != wantBackup {
			t.Errorf("backup = %q, want %q", backup, wantBackup)
		}
		for _, file := range append(untouched, wantBackup) {
			if got := filetest.Read(t, file); !bytes.Equal(got, original) {
				t.Errorf("%s holds %s, want %s", file, got, original)
			}
		}
	}

	t.Run("a folder", func(t *testing.T) {
		root, before, after := folders(t)
		link := filepath.Join(root, ".claude")
		fspermtest.Junction(t, link, before)
		path := filepath.Join(link, "settings.json")
		holder := hold(t, path, windows.GENERIC_READ, shareAll)

		var backup string
		var err error
		deadlinetest.Waited(t, func() {
			releaseAfter(holder, letGoAfter)
			time.AfterFunc(letGoAfter, func() {
				if err := os.Remove(link); err != nil {
					t.Error(err)
				}
				fspermtest.Junction(t, link, after)
			})
			backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
		})

		assertStopped(t, path, filepath.Join(before, "settings.json"+backupSuffix), backup, err,
			filepath.Join(before, "settings.json"), filepath.Join(after, "settings.json"))
		if got := filetest.Names(t, before); len(got) != 2 {
			t.Errorf("the first folder holds %q, want the settings and their backup", got)
		}
	})

	t.Run("the file itself", func(t *testing.T) {
		root, before, after := folders(t)
		path := filepath.Join(root, "settings.json")
		fspermtest.Symlink(t, path, filepath.Join(before, "settings.json"))
		holder := hold(t, path, windows.GENERIC_READ, shareAll)

		var backup string
		var err error
		deadlinetest.Waited(t, func() {
			releaseAfter(holder, letGoAfter)
			time.AfterFunc(letGoAfter, func() {
				if err := errors.Join(os.Remove(path), os.Symlink(filepath.Join(after, "settings.json"), path)); err != nil {
					t.Error(err)
				}
			})
			backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
		})

		assertStopped(t, path, path+backupSuffix, backup, err,
			filepath.Join(before, "settings.json"), filepath.Join(after, "settings.json"))
	})
}

// Where there is no settings file yet, the new file and the token in it are
// in the folder that the path led to first.
func TestApply_CleansUpInTheFolderThatThePathLedTo(t *testing.T) {
	t.Run("the folder itself", func(t *testing.T) { cleansUpBelowALink(t, "") })
	t.Run("a folder in it whose name ends in a blank", func(t *testing.T) { cleansUpBelowALink(t, "acct ") })
}

// cleansUpBelowALink has a link above the folder called below lead elsewhere
// while Apply makes a settings file there.
func cleansUpBelowALink(t *testing.T, below string) {
	t.Helper()
	root := t.TempDir()
	before, after, link := filepath.Join(root, "before"), filepath.Join(root, "after"), filepath.Join(root, ".claude")
	// folders are those that hold the settings, before and after.
	folders := []string{exactly(filepath.Join(before, below)), exactly(filepath.Join(after, below))}
	makeFolders(t, filepath.Join(before, below), filepath.Join(after, below))
	fspermtest.Junction(t, link, before)
	path := filepath.Join(link, below, "settings.json")

	var err error
	deadlinetest.Waited(t, func() {
		held := false
		fileedit.SetBeforeRecheck(t, func() {
			if held {
				return
			}
			held = true
			scanner := hold(t, onlyTemporary(t, folders[0]), windows.GENERIC_READ, windows.FILE_SHARE_READ)
			time.AfterFunc(scannedFor, func() {
				if err := errors.Join(scanner.Close(), os.Remove(link)); err != nil {
					t.Error(err)
				}
				fspermtest.Junction(t, link, after)
			})
		})
		_, err = fileedit.Apply(context.Background(), path, nil, []byte(`{}`), applyTime)
	})

	if want := path + ": the file changed after it was read"; !errors.Is(err, fileedit.ErrChangedSincePlan) || err.Error() != want {
		t.Errorf("Apply = %v, want %s", err, want)
	}
	for _, dir := range folders {
		if got := filetest.Names(t, dir); len(got) != 0 {
			t.Errorf("%s holds %q, want nothing", dir, got)
		}
	}
}

// Someone can save the file while Apply still waits to remove its backup. By
// then that is the only copy of what the file held, so it stays.
func TestApply_KeepsTheBackupOfAFileThatChangesWhileItCleansUp(t *testing.T) {
	path := filepath.Join(pathtest.RealTempDir(t), "settings.json")
	original, theirs := []byte(`{"model": "opus"}`), []byte(`{"model": "sonnet"}`)
	filetest.Write(t, path, original)

	var backup string
	var err error
	deadlinetest.Waited(t, func() {
		fileedit.SetRename(t, func(string, string) error {
			releaseAfter(hold(t, path+backupSuffix, windows.GENERIC_READ, windows.FILE_SHARE_READ), scannedFor)
			time.AfterFunc(scannedFor/2, func() { filetest.Write(t, path, theirs) })
			return errNoRename
		})
		backup, err = fileedit.Apply(context.Background(), path, original, []byte(`{}`), applyTime)
	})

	want := "replace " + path + ": the disk is full (what it held before is kept in " + path + backupSuffix + ")"
	if !errors.Is(err, errNoRename) || err.Error() != want {
		t.Errorf("Apply = %v, want %s", err, want)
	}
	if backup != path+backupSuffix {
		t.Fatalf("backup = %q, want %q", backup, path+backupSuffix)
	}
	if got := filetest.Read(t, backup); !bytes.Equal(got, original) {
		t.Errorf("the backup holds %s, want the original settings", got)
	}
}
