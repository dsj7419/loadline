package datadir

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/vartest"
)

// dirRuns are the ways to come to the data directory dir below top. Each returns what
// it refuses dir for, and nil for one that is private or not there.
var dirRuns = map[string]func(dir, top string) error{
	"Secure": secured,
	"Make":   func(dir, _ string) error { return Make(dir) },
	"Verify": Verify,
	"Check": func(dir, top string) error {
		err := problemError(Check(dir, top))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	},
}

// exposedEmptyDir returns an empty data directory that others could write to, and the
// private folder that holds it.
func exposedEmptyDir(t *testing.T) (dir, top string) {
	t.Helper()
	top = pathtest.PrivateTop(t)
	dir = filepath.Join(top, "loadline")
	if err := fsperm.MkdirAll(dir); err != nil {
		t.Fatal(err)
	}
	fspermtest.Permissive(t, dir)
	return dir, top
}

// Another run that makes the empty data directory anew removes it first. That can come
// at each look of this one, which then fails in its own way.
func TestDataDirectory_IsJudgedAnewOnceAnotherRunRemovesIt(t *testing.T) {
	for look, before := range map[string]func(t *testing.T, act func(path string)){
		"before the look at who may change its list": func(t *testing.T, act func(path string)) {
			t.Helper()
			previous := canChangeList
			vartest.Set(t, &canChangeList, func(path string) (bool, error) { act(path); return previous(path) })
		},
		"during the look at the folders above": func(t *testing.T, act func(path string)) {
			t.Helper()
			previous, looked := movableAncestor, false
			vartest.Set(t, &movableAncestor, func(dir, top string) (fsperm.Movable, error) {
				if looked {
					return previous(dir, top)
				}
				looked = true
				act(dir)
				return fsperm.Movable{Folder: dir, Problem: dir + " is really in a folder that cannot be looked at"}, nil
			})
		},
	} {
		for name, run := range dirRuns {
			if name == "Make" && look == "during the look at the folders above" {
				continue // Make doesn't judge those.
			}
			if name == "Check" && look == "before the look at who may change its list" {
				continue // It rightly says then that the folder isn't there.
			}
			t.Run(name+", "+look, func(t *testing.T) {
				dir, top := exposedEmptyDir(t)
				removed := false
				before(t, func(path string) {
					if path != dir || removed {
						return
					}
					removed = true
					if err := os.Remove(dir); err != nil {
						t.Error(err)
					}
				})

				err := run(dir, top)

				if err != nil || !removed {
					t.Errorf("%s = %v (removed meanwhile: %t); want it to look again", name, err, removed)
				}
			})
		}
	}
}

// What has the folder's place then is judged as any other, and isn't waited for.
func TestDataDirectory_IsRefusedForWhatTheNextFolderHolds(t *testing.T) {
	for name, run := range dirRuns {
		t.Run(name, func(t *testing.T) {
			dir, top := exposedEmptyDir(t)
			previous, replaced := canChangeList, false
			vartest.Set(t, &canChangeList, func(path string) (bool, error) {
				if path == dir && !replaced {
					replaced = true
					if err := os.Remove(dir); err != nil {
						t.Error(err)
					}
					time.AfterFunc(0, func() {
						if err := fsperm.MkdirAll(dir); err != nil {
							t.Error(err)
						}
						writeAt(t, filepath.Join(dir, "notes.txt"))
					})
				}
				return previous(path)
			})
			var err error

			waited := deadlinetest.Waited(t, func() { err = run(dir, top) })

			if err == nil || !strings.Contains(err.Error(), "notes.txt") || waited >= settleBudget/2 {
				t.Errorf("%s = %v after %v; want it to refuse the folder for notes.txt, once it has looked again", name, err, waited)
			}
		})
	}
}

// Windows refuses to list a folder that another run has just opened to remove it, as
// one in use, and to open one that is being removed, with "access denied".
func TestDataDirectory_IsWaitedForWhileAnotherRunRemovesIt(t *testing.T) {
	for state, hold := range map[string]func(tb testing.TB, path string) (release func()){
		"opened to be removed": fspermtest.HoldAsRenaming,
		"being removed":        fspermtest.DeletePending,
	} {
		for name, run := range dirRuns {
			t.Run(name+", "+state, func(t *testing.T) {
				dir, top := exposedEmptyDir(t)
				release := hold(t, dir)
				otherRun := func() {
					release()
					if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
						t.Error(err)
					}
					if err := fsperm.MkdirAll(dir); err != nil {
						t.Error(err)
					}
				}
				var err error

				waited := deadlinetest.Waited(t, func() {
					time.AfterFunc(settleBudget/2, otherRun)
					err = run(dir, top)
				})

				if err != nil || waited < settleBudget/2 {
					t.Errorf("%s = %v after %v; want it to wait for the folder that the other run makes", name, err, waited)
				}
			})
		}
	}
}

// A program that isn't Loadline can have the folder open for good.
func TestDataDirectory_IsRefusedWhenItStaysOpen(t *testing.T) {
	for name, run := range dirRuns {
		t.Run(name, func(t *testing.T) {
			dir, top := exposedEmptyDir(t)
			fspermtest.HoldAsRenaming(t, dir)
			var err error

			waited := deadlinetest.Waited(t, func() { err = run(dir, top) })

			if !filehold.IsSharingViolation(err) || waited > settleBudget {
				t.Errorf("%s = %v after %v; want it to give up within %v, and to say that the folder is in use", name, err, waited, settleBudget)
			}
		})
	}
}

// The other run can have made the folder anew between the look at it and its removal.
func TestMake_KeepsTheFolderThatAnotherRunMadeAfterTheLook(t *testing.T) {
	dir, _ := exposedEmptyDir(t)
	var made fspath.FileID
	previous := removeFolder
	vartest.Set(t, &removeFolder, func(path string, judged fspath.FileID) error {
		if err := os.Remove(path); err != nil {
			t.Error(err)
		}
		if err := fsperm.MkdirAll(path); err != nil {
			t.Error(err)
		}
		made = pathtest.FolderID(t, path)
		return previous(path, judged)
	})

	if err := Make(dir); err != nil {
		t.Fatalf("Make = %v; want it to go on with the other run's folder", err)
	}

	if now := pathtest.FolderID(t, dir); now != made {
		t.Errorf("%s is the folder %v; want the one that the other run made, %v", dir, now, made)
	}
}

// What a hook or another run has put into an empty folder since the look at it stays,
// and is judged as what was there before.
func TestDataDirectory_IsJudgedAnewOnceSomethingIsPutIntoIt(t *testing.T) {
	for _, tt := range []struct{ name, folder, holds, refused string }{
		{"a hook's event", "", filepath.Join("spool", "1-0000000a.json"), ""},
		{"a file of the user's", "", "notes.txt", "notes.txt, which is not Loadline's"},
		{"the program", "bin", "loadline.exe", ""},
	} {
		for _, name := range []string{"Secure", "Make"} {
			t.Run(name+", "+tt.name, func(t *testing.T) {
				dir, top := exposedEmptyDir(t)
				folder := filepath.Join(dir, tt.folder)
				if err := os.MkdirAll(folder, 0o700); err != nil {
					t.Fatal(err)
				}
				put := filepath.Join(folder, tt.holds)
				previous, removals := removeFolder, 0
				vartest.Set(t, &removeFolder, func(path string, judged fspath.FileID) error {
					if removals++; removals == 1 && path == folder {
						if err := fsperm.MkdirAll(filepath.Dir(put)); err != nil {
							t.Error(err)
						}
						writeAt(t, put)
					}
					return previous(path, judged)
				})

				err := dirRuns[name](dir, top)

				if tt.refused == "" && err != nil || tt.refused != "" && (err == nil || !strings.Contains(err.Error(), tt.refused)) {
					t.Errorf("%s = %v; want it to judge %s, and to refuse %q", name, err, put, tt.refused)
				}
				if _, err := os.Lstat(put); err != nil || removals != 1 {
					t.Errorf("after %d removals: %v; want %s kept, and one", removals, err, put)
				}
			})
		}
	}
}

// Windows can go on saying that a folder holds something which a look at it doesn't find.
func TestDataDirectory_IsRefusedWhenAFolderStaysNotEmpty(t *testing.T) {
	for _, sub := range []string{"", "bin"} {
		for _, name := range []string{"Secure", "Make"} {
			t.Run(name+", "+filepath.Join("loadline", sub), func(t *testing.T) {
				dir, top := exposedEmptyDir(t)
				folder := filepath.Join(dir, sub)
				if err := os.MkdirAll(folder, 0o700); err != nil {
					t.Fatal(err)
				}
				vartest.Set(t, &removeFolder, func(path string, _ fspath.FileID) error {
					return &fs.PathError{Op: "remove", Path: path, Err: windows.ERROR_DIR_NOT_EMPTY}
				})
				var err error

				waited := deadlinetest.Waited(t, func() { err = dirRuns[name](dir, top) })

				if want := cannotRemake(dir, folder); err == nil || err.Error() != want || waited < settleBudget/2 || waited > settleBudget {
					t.Errorf("%s = %v after %v; want it to look again for up to %v, then %q", name, err, waited, settleBudget, want)
				}
			})
		}
	}
}

// The events of a spool made anew are gone, whatever makes the run look again.
func TestSecure_CountsTheDroppedEventsOfEveryTry(t *testing.T) {
	dir, top := exposedEmptyDir(t)
	writeAt(t, filepath.Join(dir, "spool", "1-0000000a.json"))
	token := filepath.Join(dir, "token")
	writeAt(t, token)
	previous, moved := foreignOwner, false
	vartest.Set(t, &foreignOwner, func(path string) (fsperm.Owner, error) {
		// The walk comes to the token after the spool, which is private by then.
		if private, err := fsperm.EntryPrivate(filepath.Join(dir, "spool")); path != token || err != nil || !private {
			return previous(path)
		}
		moved = true
		if err := os.Rename(dir, filepath.Join(top, "moved")); err != nil {
			t.Error(err)
		}
		if err := fsperm.MkdirAll(dir); err != nil {
			t.Error(err)
		}
		return fsperm.Owner{Name: "a stranger"}, nil
	})

	dropped, err := Secure(dir, top)

	if err != nil || dropped != 1 || !moved {
		t.Errorf("Secure = %d, %v (the directory was moved after the spool: %t); want 1 dropped event, and nil", dropped, err, moved)
	}
}

// strangersFolder makes path, which is not there, a folder that looks as private as one
// of Loadline's, and has each look at who owns it say a stranger for the rest of the
// test, but for no other folder that gets its place.
func strangersFolder(t *testing.T, path string) fspath.FileID {
	t.Helper()
	if err := fsperm.MkdirAll(path); err != nil {
		t.Fatal(err)
	}
	stranger, theirs := fsperm.Owner{Name: "a stranger"}, pathtest.FolderID(t, path)
	isTheirs := func(p string) bool {
		entry, err := fspath.Inspect(p)
		return err == nil && entry.ID == theirs
	}
	previousOwner := foreignOwner
	vartest.Set(t, &foreignOwner, func(p string) (fsperm.Owner, error) {
		if isTheirs(p) {
			return stranger, nil
		}
		return previousOwner(p)
	})
	previousMovable := movableAncestor
	vartest.Set(t, &movableAncestor, func(dir, top string) (fsperm.Movable, error) {
		if isTheirs(dir) {
			return ownedFolder(dir, stranger), nil
		}
		return previousMovable(dir, top)
	})
	return theirs
}

// Once a folder has been made anew, it has to be private and the user's.
func TestDataDirectory_RefusesAStrangersFolderOnceItIsMadeAnew(t *testing.T) {
	stranger := fsperm.Owner{Name: "a stranger"}
	beforeItsRemoval := func(t *testing.T, folder string, put func()) {
		t.Helper()
		previous := removeFolder
		vartest.Set(t, &removeFolder, func(path string, judged fspath.FileID) error {
			if path == folder {
				if err := os.Remove(path); err != nil {
					t.Error(err)
				}
				put()
			}
			return previous(path, judged)
		})
	}
	beforeItIsMade := func(t *testing.T, folder string, put func()) {
		t.Helper()
		vartest.Set(t, &beforeRemadeMkdir, func(path string) {
			if path == folder {
				put()
			}
		})
	}
	for _, tt := range []struct {
		name, folder string
		before       func(t *testing.T, folder string, put func())
		want         func(path string) string
	}{
		{"the directory, before its removal", "", beforeItsRemoval, func(path string) string { return folderReport(ownedFolder(path, stranger)) }},
		{"the directory, before it is made", "", beforeItIsMade, func(path string) string { return folderReport(ownedFolder(path, stranger)) }},
		{"bin, before its removal", "bin", beforeItsRemoval, func(path string) string { return ownFileReport(path, stranger) }},
		{"bin, before it is made", "bin", beforeItIsMade, func(path string) string { return ownFileReport(path, stranger) }},
		{"the spool, before it is made", "spool", beforeItIsMade, func(path string) string { return ownFileReport(path, stranger) }},
	} {
		for _, name := range []string{"Secure", "Make"} {
			t.Run(name+", "+tt.name, func(t *testing.T) {
				dir, top := exposedEmptyDir(t)
				folder := filepath.Join(dir, tt.folder)
				if err := os.MkdirAll(folder, 0o700); err != nil {
					t.Fatal(err)
				}
				var theirs fspath.FileID
				puts := 0
				tt.before(t, folder, func() {
					puts++
					theirs = strangersFolder(t, folder)
				})

				err := dirRuns[name](dir, top)

				if want := tt.want(folder); err == nil || err.Error() != want || puts != 1 {
					t.Errorf("%s = %v after %d folders of a stranger's; want %q after one", name, err, puts, want)
				}
				if now := pathtest.FolderID(t, folder); now != theirs {
					t.Errorf("%s is the folder %v; want the stranger's left there, %v", folder, now, theirs)
				}
			})
		}
	}
}

// Who owns the directory is judged once it is private, and before anything in it
// changes. One that is not there for that look is judged from the start.
func TestDataDirectory_IsTheUsersOnceItIsPrivate(t *testing.T) {
	beforeItIsPrivate := func(t *testing.T, _ string, put func()) {
		t.Helper()
		previous, looks := syncRoot, 0
		vartest.Set(t, &syncRoot, func(path string) (root, provider string, under bool, err error) {
			// Verify takes the first look, and the second one comes just before the
			// directory is made private.
			if looks++; looks == 2 {
				put()
			}
			return previous(path)
		})
	}
	beforeItIsMade := func(t *testing.T, dir string, put func()) {
		t.Helper()
		made := false
		vartest.Set(t, &beforeRemadeMkdir, func(path string) {
			if path == dir && !made {
				made = true
				put()
			}
		})
	}
	for _, tt := range []struct {
		name, run string
		before    func(t *testing.T, dir string, put func())
	}{
		{"Secure, before it is made private", "Secure", beforeItIsPrivate},
		{"Secure, before it is made anew", "Secure", beforeItIsMade},
		{"Make, before it is made anew", "Make", beforeItIsMade},
	} {
		for _, then := range []string{"stays", "is away for the look", "goes before the look"} {
			t.Run(tt.name+", one that "+then, func(t *testing.T) {
				dir, top := exposedEmptyDir(t)
				away := filepath.Join(top, "away")
				move := func(from, to string) {
					if err := os.Rename(from, to); err != nil {
						t.Error(err)
					}
				}
				var theirs fspath.FileID
				var list []byte
				puts, looks := 0, 0
				tt.before(t, dir, func() {
					puts++
					if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
						t.Error(err)
					}
					theirs = strangersFolder(t, dir)
					token := filepath.Join(dir, "token")
					writeAt(t, token)
					fspermtest.Grant(t, token, fspermtest.Write, windows.NO_INHERITANCE)
					list = fspermtest.Descriptor(t, token)
					previous := foreignOwner
					vartest.Set(t, &foreignOwner, func(path string) (fsperm.Owner, error) {
						if path != dir {
							return previous(path)
						}
						if looks++; looks > 1 || then == "stays" {
							return previous(path)
						}
						move(dir, away)
						if then == "is away for the look" {
							defer move(away, dir)
						}
						return previous(path)
					})
				})

				err := dirRuns[tt.run](dir, top)

				if puts != 1 || looks == 0 {
					t.Fatalf("%d folders of a stranger's, and %d looks at the owner; want one, and one look at least", puts, looks)
				}
				holds := dir
				if then == "goes before the look" {
					holds = away
					if private, privateErr := fsperm.DirPrivate(dir); err != nil || privateErr != nil || !private {
						t.Errorf("%s = %v, and %s is private: %t, %v; want it to make one of the user's own", tt.run, err, dir, private, privateErr)
					}
				} else if want := folderReport(ownedFolder(dir, fsperm.Owner{Name: "a stranger"})); err == nil || err.Error() != want {
					t.Errorf("%s = %v; want %q", tt.run, err, want)
				}
				if now := pathtest.FolderID(t, holds); now != theirs {
					t.Errorf("%s is the folder %v; want the stranger's, %v", holds, now, theirs)
				}
				if now := fspermtest.Descriptor(t, filepath.Join(holds, "token")); !bytes.Equal(now, list) {
					t.Errorf("%s changed the access list of the token in the stranger's folder", tt.run)
				}
			})
		}
	}
}

// A folder above the directory that isn't there at first is judged once it is, and
// before anything in the directory changes.
func TestSecure_JudgesAFolderAboveThatIsMadeMeanwhile(t *testing.T) {
	top := pathtest.PrivateTop(t)
	above := filepath.Join(top, "new")
	dir := filepath.Join(above, "loadline")
	token := filepath.Join(dir, "token")
	var list []byte
	previous, looks := syncRoot, 0
	vartest.Set(t, &syncRoot, func(path string) (root, provider string, under bool, err error) {
		// Verify takes the first look, and the second one comes just before the
		// directory is made private.
		if looks++; looks == 2 {
			if err := os.Mkdir(above, 0o700); err != nil {
				t.Error(err)
			}
			fspermtest.Permissive(t, above)
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Error(err)
			}
			writeAt(t, token)
			fspermtest.Grant(t, token, fspermtest.Write, windows.NO_INHERITANCE)
			list = fspermtest.Descriptor(t, token)
		}
		return previous(path)
	})

	_, err := Secure(dir, top)

	if want := Verify(dir, top); err == nil || want == nil || err.Error() != want.Error() || !strings.Contains(err.Error(), above+" lets ") {
		t.Errorf("Secure = %v after %d looks; want it to refuse %s as Verify does: %v", err, looks, above, want)
	}
	if now := fspermtest.Descriptor(t, token); !bytes.Equal(now, list) {
		t.Errorf("Secure changed the access list of %s; want it left as it was", token)
	}
}

// The folder can be the same one again after a look that didn't find it.
func TestSecure_LooksAgainAtADirectoryThatWasAwayForTheLook(t *testing.T) {
	dir, top := exposedEmptyDir(t)
	if err := fsperm.PrivateHere(dir); err != nil {
		t.Fatal(err)
	}
	away, looks := filepath.Join(top, "away"), 0
	previous := foreignOwner
	vartest.Set(t, &foreignOwner, func(path string) (fsperm.Owner, error) {
		if looks++; looks > 1 {
			return previous(path)
		}
		if err := os.Rename(dir, away); err != nil {
			t.Error(err)
		}
		defer func() {
			if err := os.Rename(away, dir); err != nil {
				t.Error(err)
			}
		}()
		return previous(path)
	})

	_, err := Secure(dir, top)

	if err != nil || looks != 2 {
		t.Errorf("Secure = %v after %d looks at the owner; want nil after 2", err, looks)
	}
}

// The folder is another one than before here too, but not one that a run of Loadline
// made.
func TestMake_RefusesADataDirectoryThatAnotherProgramMadeFirst(t *testing.T) {
	dir, _ := exposedEmptyDir(t)
	planted := 0
	vartest.Set(t, &beforeRemadeMkdir, func(path string) {
		planted++
		if err := fsperm.MkdirAll(path); err != nil {
			t.Error(err)
		}
		fspermtest.Permissive(t, path)
	})

	err := Make(dir)

	if err == nil || !strings.Contains(err.Error(), "another program created it first") || planted != 1 {
		t.Errorf("Make = %v after %d folders of another program; want it refused at the first", err, planted)
	}
}
