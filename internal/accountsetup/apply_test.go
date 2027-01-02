package accountsetup

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/vartest"
)

func TestApply_RealFolders(t *testing.T) {
	l := newHome(t)
	filetest.Remove(t, filepath.Join(l.Main, "commands", "dock.md"))
	filetest.Remove(t, filepath.Join(l.Main, "commands"))
	steps := mustPlanSteps(t, l)

	applied := mustApply(t, steps)

	if want := (Applied{Steps: steps}); !reflect.DeepEqual(applied, want) {
		t.Errorf("Apply = %+v; want %+v", applied, want)
	}
	wantShared(t, l)
	if got := filetest.Tree(t, l.Folder)[memoryFile]; got != filetest.FileOf(memoryImport+newlineHere()) {
		t.Errorf("CLAUDE.md is %q; want the import", got)
	}
	fileAt(t, filepath.Join(l.Folder, "commands", "moor.md"), "a command")
	if got := filetest.Tree(t, l.Main)["commands/moor.md"]; got != filetest.FileOf("a command") {
		t.Errorf("written in the account's folder, the main account's holds %q; want the file", got)
	}
	appendTo(t, filepath.Join(l.Folder, historyFile), ", a prompt")
	if got := filetest.Tree(t, l.Main)[historyFile]; got != filetest.FileOf("the main account's .claude/history.jsonl, a prompt") {
		t.Errorf("after a prompt on the account, the main account's history is %q; want it there", got)
	}
	if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("planned again: %+v; want nothing", setup)
	}
}

func newlineHere() string {
	if runtime.GOOS == "windows" {
		return "\r\n"
	}
	return "\n"
}

// appendTo adds text to the file path, as Claude Code adds a prompt.
func appendTo(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = file.WriteString(text)
	if err := errors.Join(err, file.Close()); err != nil {
		t.Fatal(err)
	}
}

// usedByHand is a home with an account whose folder was made by hand and used:
// it has a file or folder of every kind, a history of its own and empty folders
// where links belong, one of them to a folder that the main account lacks.
func usedByHand(t *testing.T) Layout {
	t.Helper()
	l := newHome(t)
	useAccount(t, l)
	fileAt(t, filepath.Join(l.Folder, historyFile), "account b's history.jsonl")
	folderAt(t, filepath.Join(l.Folder, "skills"))
	folderAt(t, filepath.Join(l.Folder, "agents"))
	folderAt(t, filepath.Join(l.Folder, "projects"))
	filetest.Remove(t, filepath.Join(l.Main, "agents", "pilot.md"))
	filetest.Remove(t, filepath.Join(l.Main, "agents"))
	return l
}

func TestApply_KeepsEveryFileAndGoesOnFromAnyStep(t *testing.T) {
	for name, home := range map[string]struct {
		make  func(t *testing.T) Layout
		steps int
	}{
		"a new account":              {newHome, 10},
		"an account's folder in use": {usedByHand, 14},
	} {
		if steps := mustPlanSteps(t, home.make(t)); len(steps) != home.steps {
			t.Fatalf("%s: the steps are %q; want %d", name, lines(steps), home.steps)
		}
		for done := range home.steps + 1 {
			t.Run(fmt.Sprintf("%s, stopped after %d steps", name, done), func(t *testing.T) {
				l := home.make(t)
				before := filetest.Tree(t, l.Home)

				mustApply(t, mustPlanSteps(t, l)[:done])
				wantFilesKept(t, l.Home, before)

				mustApply(t, mustPlanSteps(t, l))
				wantFilesKept(t, l.Home, before)
				wantShared(t, l)
				if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
					t.Errorf("planned a third time: %+v; want nothing", setup)
				}
			})
		}
	}
}

// Whoever agreed to the steps saw these paths. Once one of them leads elsewhere,
// no step that is left is about what they saw.
func TestApply_TakesNoStepOnceAFolderLeadsElsewhere(t *testing.T) {
	for name, tt := range map[string]struct {
		home  func(t *testing.T) Layout
		steps func(t *testing.T, l Layout) []Step
	}{
		"to set up":     {usedByHand, mustPlanSteps},
		"to take apart": {sharingHome, mustPlanRemovalSteps},
	} {
		count := len(tt.steps(t, tt.home(t)))
		for which, folderIn := range map[string]func(l Layout) string{
			"the main account's": func(l Layout) string { return l.Main },
			"the account's":      func(l Layout) string { return l.Folder },
			"the launchers'":     func(l Layout) string { return l.Bin },
		} {
			for done := range count {
				t.Run(fmt.Sprintf("%s, %s, after %d steps", name, which, done), func(t *testing.T) {
					l := tt.home(t)
					steps := tt.steps(t, l)
					mustApply(t, steps[:done])
					folder := folderIn(l)
					moveTo(t, folder, folder+"-moved")
					linkAt(t, folder, folder+"-moved")
					before := filetest.Tree(t, l.Home)

					applied, err := Apply(t.Context(), steps[done:])

					if want := folder + " leads elsewhere than when Loadline looked"; err == nil || err.Error() != want || len(applied.Steps) != 0 {
						t.Errorf("Apply = %q, %v; want no step, and %q", lines(applied.Steps), err, want)
					}
					filetest.WantTree(t, l.Home, before)
				})
			}
		}
	}
}

// What has the name of the folder that this run made is another one then.
func TestApply_TakesBackNoFolderThatItDidNotMake(t *testing.T) {
	top := filepath.Dir(newHome(t).Home)
	home, other := filepath.Join(top, "link"), filepath.Join(top, "other")
	linkAt(t, home, filepath.Join(top, "home"))
	l := layoutIn(home)
	folderAt(t, filepath.Join(other, filepath.Base(l.Folder)))
	steps := mustPlanSteps(t, l)
	vartest.Set(t, &linkDir, func(string, string) error {
		filetest.Remove(t, home)
		linkAt(t, home, other)
		return nil
	})

	applied, err := Apply(t.Context(), steps)

	if want := lines(steps[:2]); !errors.Is(err, ErrLeadsElsewhere) || !slices.Equal(lines(applied.Steps), want) {
		t.Errorf("Apply = %q, %v; want %q, and then a refusal", lines(applied.Steps), err, want)
	}
	if names := filetest.Names(t, other); len(names) != 1 {
		t.Errorf("the other home holds %q; want its folder %s", names, filepath.Base(l.Folder))
	}
}

// ledElsewhere is an FS in which path led to another place than it does.
type ledElsewhere struct {
	FS
	path string
}

func (f ledElsewhere) Place(path string) string {
	if path == f.path {
		return filepath.Join(filepath.Dir(path), "elsewhere")
	}
	return f.FS.Place(path)
}

func TestApply_GoesByWhereEachPathLed(t *testing.T) {
	l := sharingHome(t)
	filetest.Remove(t, filepath.Join(l.Folder, memoryFile))
	before := filetest.Tree(t, l.Home)
	for _, path := range []string{l.Main, l.Folder, filepath.Join(l.Folder, settingsName), l.Bin} {
		setup, err := Plan(l, ledElsewhere{OSFS{}, path}, testNow)
		if err != nil {
			t.Fatal(err)
		}
		removal, err := PlanRemoval(l, ledElsewhere{OSFS{}, path})
		if err != nil {
			t.Fatal(err)
		}
		for name, steps := range map[string][]Step{"Plan": setup.Steps, "PlanRemoval": removal.Steps} {
			_, err := Apply(t.Context(), steps)
			if want := path + " leads elsewhere than when Loadline looked"; !errors.Is(err, ErrLeadsElsewhere) || err.Error() != want {
				t.Errorf("Apply of the %d steps of %s = %v; want %q", len(steps), name, err, want)
			}
		}
	}
	filetest.WantTree(t, l.Home, before)
}

// A tool can write a whole folder anew. It is at the path that was agreed to, and
// each step looks at what is in it.
func TestApply_GoesOnInAnotherOrdinaryFolder(t *testing.T) {
	l := usedByHand(t)
	steps := mustPlanSteps(t, l)
	for _, folder := range []string{l.Main, l.Folder, l.Bin} {
		moveTo(t, folder, folder+"-moved")
		if err := os.CopyFS(folder, os.DirFS(folder+"-moved")); err != nil {
			t.Fatal(err)
		}
	}

	mustApply(t, steps)

	wantShared(t, l)
}

// One that comes in the last step has nothing left to end.
func TestApply_AnInterruptBeginsNoFurtherStep(t *testing.T) {
	steps := mustPlanSteps(t, newHome(t))
	for i, during := range steps {
		if during.Op == MakeDir {
			continue // Nothing can interrupt it from within.
		}
		t.Run(fmt.Sprintf("during step %d", i+1), func(t *testing.T) {
			l := newHome(t)
			before := filetest.Tree(t, l.Home)
			steps := mustPlanSteps(t, l)
			ctx, interrupt := context.WithCancel(t.Context())
			defer interrupt()
			interruptAt := func(link string) {
				if link == steps[i].Path {
					interrupt()
				}
			}
			vartest.Set(t, &linkDir, func(link, target string) error {
				interruptAt(link)
				return fslink.LinkDir(link, target)
			})
			vartest.Set(t, &hardLink, func(link, target string) error {
				interruptAt(link)
				return fslink.HardLink(link, target)
			})

			applied, err := Apply(ctx, steps)

			if last := i == len(steps)-1; last && err != nil || !last && (!errors.Is(err, ErrInterrupted) || err.Error() != "interrupted") {
				t.Errorf("Apply = %v; want that it was interrupted, unless nothing was left to do", err)
			}
			if got, want := lines(applied.Steps), lines(steps[:i+1]); !slices.Equal(got, want) {
				t.Errorf("the steps done are\n%q\nwant\n%q", got, want)
			}
			if ctx.Err() == nil {
				t.Error("the interrupt never came")
			}
			mustApply(t, mustPlanSteps(t, l))
			wantFilesKept(t, l.Home, before)
			wantShared(t, l)
		})
	}
}

func TestApply_BeginsNothingOnceInterrupted(t *testing.T) {
	l := newHome(t)
	before := filetest.Tree(t, l.Home)
	ctx, interrupt := context.WithCancel(t.Context())
	interrupt()

	applied, err := Apply(ctx, mustPlanSteps(t, l))

	if !errors.Is(err, ErrInterrupted) || len(applied.Steps) != 0 {
		t.Errorf("Apply = %+v, %v; want no step, and that it was interrupted", applied, err)
	}
	filetest.WantTree(t, l.Home, before)
}

func TestApply_GoesOnAfterAStopWithinAStep(t *testing.T) {
	stopped := errors.New("stopped")
	for name, stop := range map[string]func(t *testing.T){
		"while the shared history has a temporary name": func(t *testing.T) {
			t.Helper()
			vartest.Set(t, &hardLink, func(link, target string) error {
				err := fslink.HardLink(link, target)
				if strings.HasPrefix(filepath.Base(link), "."+historyFile) {
					err = errors.Join(err, stopped)
				}
				return err
			})
		},
		"once the history has lost its own name": func(t *testing.T) {
			t.Helper()
			vartest.Set(t, &rename, func(from, to string) error { return errors.Join(os.Rename(from, to), stopped) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := usedByHand(t)
			before := filetest.Tree(t, l.Home)
			steps := mustPlanSteps(t, l)
			stop(t)

			if _, err := Apply(t.Context(), steps); !errors.Is(err, stopped) {
				t.Fatalf("Apply = %v; want that it stopped", err)
			}
			wantFilesKept(t, l.Home, before)

			hardLink, rename = fslink.HardLink, os.Rename
			mustApply(t, mustPlanSteps(t, l))
			wantFilesKept(t, l.Home, before)
			wantShared(t, l)
		})
	}
}

func TestApply_LeavesNoHalfWrittenFile(t *testing.T) {
	l := newHome(t)
	setUp(t, l)
	filetest.Remove(t, filepath.Join(l.Folder, memoryFile))
	before := filetest.Tree(t, l.Home)
	stopped := errors.New("stopped")
	vartest.Set(t, &hardLink, func(link, target string) error {
		if link != filepath.Join(l.Folder, memoryFile) {
			t.Errorf("%s gets a name; want CLAUDE.md", link)
		}
		if got := filetest.Tree(t, l.Folder)[filepath.Base(target)]; got != filetest.FileOf(memoryImport+newlineHere()) {
			t.Errorf("what becomes CLAUDE.md is %q; want all of it", got)
		}
		return stopped
	})

	if _, err := Apply(t.Context(), mustPlanSteps(t, l)); !errors.Is(err, stopped) {
		t.Errorf("Apply = %v; want that it stopped", err)
	}
	filetest.WantTree(t, l.Home, before)
}

// The error speaks of the file that was to be made, not of a temporary one.
func TestApply_NamesTheFileItCouldNotWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", memoryFile)
	_, err := Apply(t.Context(), []Step{{Op: WriteNew, Path: path, Mode: 0o600}})
	if !errors.Is(err, fs.ErrNotExist) || !strings.HasPrefix(err.Error(), "write "+path+": ") {
		t.Errorf("Apply = %v; want fs.ErrNotExist for %s", err, path)
	}
}

// failingFile is a file that a step makes, on a disk that gives one of these
// answers instead of doing what is asked.
type failingFile struct {
	*os.File
	write, sync, close error
	// closed happens once the file is closed.
	closed func()
}

func (f failingFile) Write(content []byte) (int, error) {
	if f.write != nil {
		n, err := f.File.Write(content[:len(content)/2])
		return n, errors.Join(f.write, err)
	}
	return f.File.Write(content)
}

func (f failingFile) Sync() error { return f.sync }

func (f failingFile) Close() error {
	err := errors.Join(f.close, f.File.Close())
	f.closed()
	return err
}

// makeFail has a file that a step makes fail as with does: the one with a
// temporary name, or the one in its place. closed happens once that is closed.
func makeFail(t *testing.T, inPlace bool, with failingFile, closed func()) {
	t.Helper()
	previous := openNew
	vartest.Set(t, &openNew, func(path string, mode fs.FileMode) (newFile, error) {
		file, err := previous(path, mode)
		if err != nil || strings.HasSuffix(path, ".tmp") == inPlace {
			return file, err
		}
		opened, ok := file.(*os.File)
		if !ok {
			t.Fatalf("a step writes to a %T; want an *os.File", file)
		}
		with.File, with.closed = opened, closed
		return with, nil
	})
}

func TestApply_LeavesNothingOfAFileItCouldNotWrite(t *testing.T) {
	refused := errors.New("the disk is full")
	for fails, with := range map[string]failingFile{
		"write": {write: refused}, "sync": {sync: refused}, "close": {close: refused},
	} {
		for kind, link := range map[string]func(string, string) error{
			"hard links":    fslink.HardLink,
			"no hard links": func(string, string) error { return fslink.ErrHardLinkUnsupported },
		} {
			t.Run("a "+fails+" fails, "+kind, func(t *testing.T) {
				top := t.TempDir()
				path := filepath.Join(top, memoryFile)
				vartest.Set(t, &hardLink, link)
				makes := 0
				makeFail(t, kind == "no hard links", with, func() { makes++ })

				applied, err := Apply(t.Context(), []Step{{Op: WriteNew, Path: path, Content: []byte("new"), Mode: 0o600}})

				if !errors.Is(err, refused) || err.Error() != "write "+path+": the disk is full" || len(applied.Steps) != 0 {
					t.Errorf("Apply = %+v, %v; want no step, and that %s could not be written", applied, err, path)
				}
				if makes != 1 {
					t.Errorf("%d files failed; want one, or the test proves nothing", makes)
				}
				filetest.WantTree(t, top, map[string]string{".": "a folder"})
			})
		}
	}
}

func TestApply_TakesAwayOnlyWhatItWrote(t *testing.T) {
	refused := errors.New("the disk is full")
	put := func(content string) func(t *testing.T, path string) {
		return func(t *testing.T, path string) {
			t.Helper()
			replaceBy(t, path, content)
		}
	}
	add := func(t *testing.T, path string) { t.Helper(); appendTo(t, path, ", and mine") }
	remove := func(t *testing.T, path string) { t.Helper(); filetest.Remove(t, path) }
	for _, tt := range []struct {
		name string
		// closed happens once the file is closed, and atWorst after it was
		// looked at and right before it gets another name.
		closed, atWorst func(t *testing.T, path string)
		// want is what there is then. NAMED stands for the name in the error.
		want map[string]string
	}{
		{"another file came", put("mine"), nil, map[string]string{memoryFile: filetest.FileOf("mine")}},
		{"another file came that holds the same", put("new"), nil, map[string]string{memoryFile: filetest.FileOf("new")}},
		{"something was added", add, nil, map[string]string{memoryFile: filetest.FileOf("new, and mine")}},
		{"it is gone", remove, nil, map[string]string{}},
		{"another file came at the last moment", nil, put("mine"), map[string]string{"NAMED": filetest.FileOf("mine")}},
		{"something was added at the last moment", nil, add, map[string]string{"NAMED": filetest.FileOf("new, and mine")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			top := t.TempDir()
			path := filepath.Join(top, memoryFile)
			vartest.Set(t, &hardLink, func(string, string) error { return fslink.ErrHardLinkUnsupported })
			makeFail(t, true, failingFile{sync: refused}, func() {
				if tt.closed != nil {
					tt.closed(t, path)
				}
			})
			vartest.Set(t, &rename, func(from, to string) error {
				if tt.atWorst != nil {
					tt.atWorst(t, path)
				}
				return os.Rename(from, to)
			})

			_, err := Apply(t.Context(), []Step{{Op: WriteNew, Path: path, Content: []byte("new"), Mode: 0o600}})

			if !errors.Is(err, refused) || !strings.HasPrefix(err.Error(), "write "+path+": the disk is full") {
				t.Fatalf("Apply = %v; want that %s could not be written", err, path)
			}
			named := regexp.MustCompile(regexp.QuoteMeta(memoryFile) + `\.unfinished-[A-Z2-7]{26}`).FindString(err.Error())
			want := map[string]string{".": "a folder"}
			for name, is := range tt.want {
				want[strings.Replace(name, "NAMED", named, 1)] = is
			}
			filetest.WantTree(t, top, want)
		})
	}
}

func TestApply_LeavesAnEmptyHistoryItCouldNotFinish(t *testing.T) {
	refused := errors.New("the disk is full")
	for fails, with := range map[string]failingFile{"sync": {sync: refused}, "close": {close: refused}} {
		for name, prompt := range map[string]string{"nobody writes": "", "a program writes into it": "a prompt"} {
			t.Run("a "+fails+" fails, "+name, func(t *testing.T) {
				top := t.TempDir()
				path := filepath.Join(top, historyFile)
				vartest.Set(t, &hardLink, func(string, string) error { return fslink.ErrHardLinkUnsupported })
				var open *os.File
				makeFail(t, true, with, func() {
					if prompt == "" {
						return
					}
					file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
					if err != nil {
						t.Fatal(err)
					}
					open = file
				})

				_, err := Apply(t.Context(), []Step{{Op: WriteNew, Path: path, Mode: 0o600}})

				if open != nil {
					_, writeErr := open.WriteString(prompt)
					if err := errors.Join(writeErr, open.Close()); err != nil {
						t.Fatal(err)
					}
				}
				if !errors.Is(err, refused) || err.Error() != "write "+path+": the disk is full" {
					t.Errorf("Apply = %v; want that %s could not be written, and no more", err, path)
				}
				filetest.WantTree(t, top, map[string]string{".": "a folder", historyFile: filetest.FileOf(prompt)})
			})
		}
	}
}

func TestApply_SaysThatHalfAFileStays(t *testing.T) {
	path := filepath.Join(t.TempDir(), memoryFile)
	full, held := errors.New("the disk is full"), errors.New("the file is in use")
	vartest.Set(t, &hardLink, func(string, string) error { return fslink.ErrHardLinkUnsupported })
	vartest.Set(t, &rename, func(from, to string) error { return &os.LinkError{Op: "rename", Old: from, New: to, Err: held} })
	makeFail(t, true, failingFile{write: full}, func() {})

	_, err := Apply(t.Context(), []Step{{Op: WriteNew, Path: path, Content: []byte("new!"), Mode: 0o600}})

	want := "write " + path + ": the disk is full; what was written of it stays there: the file is in use"
	if !errors.Is(err, full) || !errors.Is(err, held) || err.Error() != want {
		t.Errorf("Apply = %v; want both errors, as %q", err, want)
	}
	filetest.WantTree(t, filepath.Dir(path), map[string]string{".": "a folder", memoryFile: filetest.FileOf("ne")})
}

func TestApply_MoveAsideGivesANameThatNoFileHas(t *testing.T) {
	l := usedByHand(t)
	for _, name := range []string{firstBackup, firstBackup + "-AAAAAAAAAAAAAAAAAAAAAAAAAA"} {
		fileAt(t, filepath.Join(l.Folder, name), "an earlier "+name)
	}
	before := filetest.Tree(t, l.Home)
	steps := mustPlanSteps(t, l)

	applied := mustApply(t, steps)

	given := movedTo(t, applied)
	wantFilesKept(t, l.Home, before)
	if got := filetest.Tree(t, l.Folder)[given]; got != filetest.FileOf("account b's history.jsonl") {
		t.Errorf("%s is %q; want the account's history", given, got)
	}
	if got := lines(about(steps, l.Folder, historyFile))[0]; got != "moved    history.jsonl to "+firstBackup+"-*" {
		t.Errorf("the plan says %q; want that the name ends in something random", got)
	}
	want := []string{"moved    history.jsonl to " + given, "linked   history.jsonl"}
	if got := lines(about(applied.Steps, l.Folder, historyFile)); !slices.Equal(got, want) {
		t.Errorf("the steps done are %q; want %q", got, want)
	}
	if applied.Warnings != nil {
		t.Errorf("Warnings = %q; want none", applied.Warnings)
	}
	wantShared(t, l)

	other := usedByHand(t)
	if again := movedTo(t, mustApply(t, mustPlanSteps(t, other))); again == given {
		t.Errorf("another history of the same second got the name %s too", again)
	}
}

func TestApply_HistoryOnAFileSystemWithoutHardLinksOnlyWarns(t *testing.T) {
	for _, tt := range []struct {
		name string
		make func(t *testing.T) Layout
		// history is what the account has instead of the shared one.
		history string
		// volumes says that hard links fail between the two folders alone.
		volumes bool
	}{
		{"a new account", newHome, "", false},
		{"an account with a history of its own", usedByHand, filetest.FileOf("account b's history.jsonl"), false},
		{"a new account on another volume", newHome, "", true},
		{"an account with a history of its own on another volume", usedByHand, filetest.FileOf("account b's history.jsonl"), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := tt.make(t)
			before := filetest.Tree(t, l.Home)
			vartest.Set(t, &hardLink, func(link, target string) error {
				if tt.volumes && filepath.Dir(link) == filepath.Dir(target) {
					return fslink.HardLink(link, target)
				}
				refused := &os.LinkError{Op: "link", Old: target, New: link, Err: errors.New("operation not supported")}
				return fmt.Errorf("give %s the second name %s: %w: %w", target, link, fslink.ErrHardLinkUnsupported, refused)
			})
			warning := []string{"history.jsonl is not shared: it cannot be hard-linked. The file system has no hard links, " +
				"the two folders are on two volumes, or the system does not allow it."}

			applied := mustApply(t, mustPlanSteps(t, l))

			if !slices.Equal(applied.Warnings, warning) || len(about(applied.Steps, l.Folder, historyFile)) != 0 {
				t.Errorf("Apply = %+v; want the warning %q and no step of the history", applied, warning)
			}
			after := filetest.Tree(t, l.Home)
			if got := after[".claude-b/"+historyFile]; got != tt.history {
				t.Errorf("the account's history is %q; want %q", got, tt.history)
			}
			wantFilesKept(t, l.Home, before)
			for _, name := range SharedDirs {
				if got := after[".claude-b/"+name]; !strings.HasPrefix(got, "a link to ") {
					t.Errorf("%s is %q; want a link", name, got)
				}
			}
			if got := after[".claude-b/"+memoryFile]; got != filetest.FileOf(memoryImport+newlineHere()) {
				t.Errorf("CLAUDE.md is %q; want the import", got)
			}

			again := mustApply(t, mustPlanSteps(t, l))

			if want := (Applied{Warnings: warning}); !reflect.DeepEqual(again, want) {
				t.Errorf("applied again: %+v; want %+v", again, want)
			}
			filetest.WantTree(t, l.Home, after)
		})
	}
}

func TestApply_NeverOverwrites(t *testing.T) {
	for op, step := range map[string]func(l Layout, path string) Step{
		"MakeDir": func(_ Layout, path string) Step { return Step{Op: MakeDir, Path: path, Mode: 0o700} },
		"LinkDir": func(l Layout, path string) Step {
			return Step{Op: LinkDir, Path: path, Target: filepath.Join(l.Main, "skills")}
		},
		"HardLink": func(l Layout, path string) Step {
			return Step{Op: HardLink, Path: path, Target: filepath.Join(l.Main, historyFile)}
		},
		"WriteNew": func(_ Layout, path string) Step {
			return Step{Op: WriteNew, Path: path, Content: []byte("new"), Mode: 0o600}
		},
	} {
		for name, put := range map[string]func(t *testing.T, l Layout, path string){
			"a file":          func(t *testing.T, _ Layout, path string) { t.Helper(); fileAt(t, path, "mine") },
			"an empty file":   func(t *testing.T, _ Layout, path string) { t.Helper(); fileAt(t, path, "") },
			"an empty folder": func(t *testing.T, _ Layout, path string) { t.Helper(); folderAt(t, path) },
			"a folder":        func(t *testing.T, _ Layout, path string) { t.Helper(); fileAt(t, filepath.Join(path, "moor"), "mine") },
			"a link": func(t *testing.T, l Layout, path string) {
				t.Helper()
				linkAt(t, path, filepath.Join(l.Main, "agents"))
			},
			"a link gone dead": func(t *testing.T, l Layout, path string) {
				t.Helper()
				deadLinkAt(t, path, filepath.Join(l.Home, "gone"))
			},
		} {
			t.Run(op+" where there is "+name, func(t *testing.T) {
				l := newHome(t)
				folderAt(t, l.Folder)
				path := filepath.Join(l.Folder, "taken")
				put(t, l, path)
				before := filetest.Tree(t, l.Home)

				applied, err := Apply(t.Context(), []Step{step(l, path)})

				if !errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), path) || len(applied.Steps) != 0 {
					t.Fatalf("Apply = %+v, %v; want no step, and fs.ErrExist for %s", applied, err, path)
				}
				if strings.Contains(err.Error(), ".tmp") {
					t.Errorf("Apply = %v; want no word of a temporary name", err)
				}
				filetest.WantTree(t, l.Home, before)
			})
		}
	}
}

// deadLinkAt makes path a link to target, which does not exist.
func deadLinkAt(t *testing.T, path, target string) {
	t.Helper()
	folderAt(t, target)
	linkAt(t, path, target)
	filetest.Remove(t, target)
}

func TestApply_WritesOnAFileSystemWithoutHardLinks(t *testing.T) {
	vartest.Set(t, &hardLink, func(string, string) error { return fslink.ErrHardLinkUnsupported })
	top := t.TempDir()
	step := Step{Op: WriteNew, Path: filepath.Join(top, memoryFile), Content: []byte("new"), Mode: 0o600}

	mustApply(t, []Step{step})
	filetest.WantTree(t, top, map[string]string{".": "a folder", memoryFile: filetest.FileOf("new")})

	step.Content = []byte("newer")
	if _, err := Apply(t.Context(), []Step{step}); !errors.Is(err, fs.ErrExist) {
		t.Errorf("Apply = %v; want fs.ErrExist", err)
	}
	filetest.WantTree(t, top, map[string]string{".": "a folder", memoryFile: filetest.FileOf("new")})
}

func TestApply_StopsAtTheFirstSurprise(t *testing.T) {
	l := usedByHand(t)
	steps := mustPlanSteps(t, l)
	taken := filepath.Join(l.Folder, memoryFile)
	fileAt(t, taken, "mine")
	last := Step{Op: MakeDir, Path: filepath.Join(l.Home, "after"), Mode: 0o700}
	vartest.Set(t, &hardLink, func(link, target string) error {
		if link == taken {
			return fslink.HardLink(link, target)
		}
		return fslink.ErrHardLinkUnsupported
	})

	applied, err := Apply(t.Context(), append(slices.Clone(steps), last))

	if !errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), taken) {
		t.Errorf("Apply = %v; want fs.ErrExist for %s", err, taken)
	}
	want := slices.DeleteFunc(slices.Clone(steps), func(step Step) bool {
		return step.Path == taken || step.Path == filepath.Join(l.Folder, historyFile)
	})
	if !reflect.DeepEqual(applied.Steps, want) {
		t.Errorf("the steps done are %q; want %q", lines(applied.Steps), lines(want))
	}
	if len(applied.Warnings) != 1 {
		t.Errorf("Warnings = %q; want the one of the history, beside the error too", applied.Warnings)
	}
	if got := filetest.Tree(t, l.Home); got["after"] != "" || got[".claude-b/"+memoryFile] != filetest.FileOf("mine") {
		t.Errorf("after the surprise there is %q, and CLAUDE.md is %q; want nothing, and the user's", got["after"], got[".claude-b/"+memoryFile])
	}
}

func TestApply_RefusesAStepItDoesNotKnow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skills")
	if _, err := Apply(t.Context(), []Step{{Path: path}}); err == nil || err.Error() != path+": unknown step 0" {
		t.Errorf("Apply = %v; want that the step is unknown", err)
	}
}

func TestApply_LooksAgain(t *testing.T) {
	for _, tt := range []struct {
		name string
		// op and path, a name in the account's folder, pick the step applied.
		op   Op
		path string
		// change is what happens after Plan looked.
		change func(t *testing.T, l Layout, path string)
	}{
		{"a file was put into the empty folder", RemoveEmptyDir, "skills", func(t *testing.T, _ Layout, path string) {
			t.Helper()
			fileAt(t, filepath.Join(path, "desktop.ini"), "mine")
		}},
		{"a file took the empty folder's place", RemoveEmptyDir, "skills", func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			fileAt(t, path, "mine")
		}},
		{"a link took the empty folder's place", RemoveEmptyDir, "skills", func(t *testing.T, l Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			linkAt(t, path, filepath.Join(l.Main, "commands"))
		}},
		{"the empty folder is gone", RemoveEmptyDir, "skills", func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
		}},
		{"the history was linked by another run", MoveAside, historyFile, func(t *testing.T, l Layout, path string) {
			t.Helper()
			moveTo(t, path, filepath.Join(l.Folder, "moved"))
			if err := os.Link(filepath.Join(l.Main, historyFile), path); err != nil {
				t.Fatal(err)
			}
		}},
		{"a folder took the history's place", MoveAside, historyFile, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			folderAt(t, path)
		}},
		{"a link took the history's place", MoveAside, historyFile, func(t *testing.T, l Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			linkAt(t, path, filepath.Join(l.Main, "commands"))
		}},
		{"the history is gone", MoveAside, historyFile, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
		}},
		{"the main account's history is gone", HardLink, historyFile, func(t *testing.T, l Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			filetest.Remove(t, filepath.Join(l.Main, historyFile))
		}},
		{"the main account's folder is gone", LinkDir, "commands", func(t *testing.T, l Layout, _ string) {
			t.Helper()
			moveTo(t, filepath.Join(l.Main, "commands"), filepath.Join(l.Home, "commands"))
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := usedByHand(t)
			path := filepath.Join(l.Folder, tt.path)
			steps := slices.DeleteFunc(mustPlanSteps(t, l), func(step Step) bool { return step.Op != tt.op || step.Path != path })
			if len(steps) != 1 {
				t.Fatalf("Plan has %d such steps; want one", len(steps))
			}
			tt.change(t, l, path)
			before := filetest.Tree(t, l.Home)

			applied, err := Apply(t.Context(), steps)

			if err == nil || !strings.Contains(err.Error(), path) || len(applied.Steps) != 0 {
				t.Errorf("Apply = %+v, %v; want no step, and an error that names %s", applied, err, path)
			}
			filetest.WantTree(t, l.Home, before)
		})
	}
}

// replaceBy has another program put a file with content where path is, as one
// does that writes a new file and gives it the name.
func replaceBy(t *testing.T, path, content string) {
	t.Helper()
	fileAt(t, path+".new", content)
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

// A program that adds a prompt by reading the history, writing a new file and
// giving it the name can do so twice while the history is moved: once right
// before it loses the name, and once with the read while there is no history.
func TestApply_KeepsThePromptsOfAHistoryThatIsReplacedTwice(t *testing.T) {
	for name, linkedFirst := range map[string]bool{
		"the second time before the link is made": false,
		"the second time after it is made":        true,
	} {
		t.Run(name, func(t *testing.T) {
			l := usedByHand(t)
			path := filepath.Join(l.Folder, historyFile)
			earlier := filepath.Join(l.Folder, firstBackup)
			fileAt(t, earlier, "an earlier backup")
			before := filetest.Tree(t, l.Home)
			steps := mustPlanSteps(t, l)
			vartest.Set(t, &rename, func(from, to string) error {
				replaceBy(t, path, "account b's history.jsonl, the first prompt")
				return os.Rename(from, to)
			})
			vartest.Set(t, &hardLink, func(link, target string) error {
				if link != path {
					return fslink.HardLink(link, target)
				}
				if !linkedFirst {
					replaceBy(t, path, "the second prompt")
				}
				err := fslink.HardLink(link, target)
				if linkedFirst {
					replaceBy(t, path, "the second prompt")
				}
				return err
			})
			wantAll := func() {
				t.Helper()
				all := everything(t, l.Home)
				for _, line := range []string{"account b's history.jsonl, the first prompt", "the second prompt", "an earlier backup", "the main account's .claude/history.jsonl"} {
					if !strings.Contains(all, line+"\n") {
						t.Errorf("%q is nowhere. The account's folder holds %v", line, filetest.Tree(t, l.Folder))
					}
				}
				if got := filetest.Tree(t, l.Folder)[firstBackup]; got != filetest.FileOf("an earlier backup") {
					t.Errorf("the earlier backup is %q now", got)
				}
			}

			applied, err := Apply(t.Context(), steps)

			if linkedFirst != (err == nil) || !linkedFirst && (!errors.Is(err, fs.ErrExist) || !strings.Contains(err.Error(), path)) {
				t.Errorf("Apply = %v; want fs.ErrExist for %s only where it was taken before the link", err, path)
			}
			if got, given := filetest.Tree(t, l.Folder), movedTo(t, applied); got[given] != filetest.FileOf("account b's history.jsonl, the first prompt") {
				t.Errorf("%s is %q; want the history as it was when it was moved", given, got[given])
			}
			wantAll()

			hardLink, rename = fslink.HardLink, os.Rename
			mustApply(t, mustPlanSteps(t, l))
			wantAll()
			wantShared(t, l)
			delete(before, ".claude-b/"+historyFile)
			wantFilesKept(t, l.Home, before)
		})
	}
}

func TestApply_MoveAsideKeepsWhateverTookThePlace(t *testing.T) {
	for name, tt := range map[string]struct {
		come func(t *testing.T, l Layout, path string)
		// want is what then has the new name, and what is in that. COMMANDS
		// stands for the main account's folder of that name.
		want map[string]string
	}{
		"a file": {
			func(t *testing.T, _ Layout, path string) { t.Helper(); replaceBy(t, path, "a newer history") },
			map[string]string{"": filetest.FileOf("a newer history")},
		},
		"a folder": {
			func(t *testing.T, _ Layout, path string) {
				t.Helper()
				filetest.Remove(t, path)
				fileAt(t, filepath.Join(path, "moor"), "mine")
			},
			map[string]string{"": "a folder", "/moor": filetest.FileOf("mine")},
		},
		"a link": {
			func(t *testing.T, l Layout, path string) {
				t.Helper()
				filetest.Remove(t, path)
				linkAt(t, path, filepath.Join(l.Main, "commands"))
			},
			map[string]string{"": "a link to COMMANDS"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := usedByHand(t)
			path := filepath.Join(l.Folder, historyFile)
			want := filetest.Tree(t, l.Folder)
			vartest.Set(t, &rename, func(from, to string) error {
				tt.come(t, l, path)
				return os.Rename(from, to)
			})

			applied := mustApply(t, []Step{{
				Op: MoveAside, Path: path, Target: filepath.Join(l.Folder, firstBackup+"-*"), Shared: filepath.Join(l.Main, historyFile),
			}})

			delete(want, historyFile)
			for below, is := range tt.want {
				want[movedTo(t, applied)+below] = strings.Replace(is, "COMMANDS", filepath.Join(l.Main, "commands"), 1)
			}
			filetest.WantTree(t, l.Folder, want)
		})
	}
}

// A program can hold the history in a way that keeps its name.
func TestApply_MoveAsideSaysThatTheNameStays(t *testing.T) {
	l := usedByHand(t)
	path := filepath.Join(l.Folder, historyFile)
	before := filetest.Tree(t, l.Home)
	held := errors.New("the file is in use")
	vartest.Set(t, &rename, func(from, to string) error { return &os.LinkError{Op: "rename", Old: from, New: to, Err: held} })

	applied, err := Apply(t.Context(), []Step{{Op: MoveAside, Path: path, Target: filepath.Join(l.Folder, firstBackup+"-*"), Shared: filepath.Join(l.Main, historyFile)}})

	if !errors.Is(err, held) || !strings.Contains(err.Error(), path+" ") || len(applied.Steps) != 0 {
		t.Errorf("Apply = %+v, %v; want no step, and an error that names %s", applied, err, path)
	}
	filetest.WantTree(t, l.Home, before)
}

// The error says which file cannot be linked, where, and why, and has no word
// of a name that was only tried.
func TestApply_MoveAsideSaysWhyTheHistoryStays(t *testing.T) {
	l := usedByHand(t)
	path, main := filepath.Join(l.Folder, historyFile), filepath.Join(l.Main, historyFile)
	before := filetest.Tree(t, l.Home)
	vartest.Set(t, &hardLink, func(link, target string) error {
		return fmt.Errorf("give %s the second name %s: %w", target, link, &os.LinkError{Op: "link", Old: target, New: link, Err: fs.ErrPermission})
	})

	_, err := Apply(t.Context(), []Step{{Op: MoveAside, Path: path, Target: filepath.Join(l.Folder, firstBackup+"-*"), Shared: main}})

	want := path + " stays as it is, because " + main + " cannot be linked there: permission denied"
	if !errors.Is(err, fs.ErrPermission) || err.Error() != want {
		t.Errorf("Apply = %v; want %s", err, want)
	}
	filetest.WantTree(t, l.Home, before)
}

// The main account's history can be replaced while it has the second name that
// Loadline tries. That name is then the only one of the older file. It stays,
// and so does the account's history.
func TestApply_MoveAsideKeepsTheOnlyNameOfAnOlderHistory(t *testing.T) {
	l := usedByHand(t)
	path, main := filepath.Join(l.Folder, historyFile), filepath.Join(l.Main, historyFile)
	want := filetest.Tree(t, l.Home)
	var tried string
	vartest.Set(t, &hardLink, func(link, target string) error {
		err := fslink.HardLink(link, target)
		tried = link
		replaceBy(t, main, "a newer history")
		return err
	})

	_, err := Apply(t.Context(), []Step{{Op: MoveAside, Path: path, Target: filepath.Join(l.Folder, firstBackup+"-*"), Shared: main}})

	if !errors.Is(err, fslink.ErrOnlyName) || !strings.HasPrefix(err.Error(), path+" stays as it is") || !strings.Contains(err.Error(), tried) {
		t.Errorf("Apply = %v; want fslink.ErrOnlyName in an error that names %s and %s", err, path, tried)
	}
	want[".claude-b/"+filepath.Base(tried)] = want[".claude/"+historyFile]
	want[".claude/"+historyFile] = filetest.FileOf("a newer history")
	filetest.WantTree(t, l.Home, want)
}

// On Windows a junction cannot lead to a home directory on a network share.
func TestApply_LeavesNoEmptyFolderOnANetworkShare(t *testing.T) {
	const signIn = ".claude-b/.claude.json"
	for _, tt := range []struct {
		name string
		// was says that the account's folder is there before Plan looks, and
		// signsIn that Claude Code writes into it before the first link.
		was, signsIn bool
		// steps is how many steps count as done.
		steps int
	}{
		{"a new account", false, false, 0},
		{"an empty folder that was there", true, false, 0},
		{"a new account that signs in meanwhile", false, true, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newHome(t)
			if tt.was {
				folderAt(t, l.Folder)
			}
			want := filetest.Tree(t, l.Home)
			if tt.signsIn {
				want[".claude-b"], want[signIn] = "a folder", filetest.FileOf("account b's")
			}
			vartest.Set(t, &linkDir, func(link, target string) error {
				if tt.signsIn {
					fileAt(t, filepath.Join(l.Home, filepath.FromSlash(signIn)), "account b's")
				}
				return fmt.Errorf("link %s to %s: %w", link, target, fslink.ErrNetworkTarget)
			})

			applied, err := Apply(t.Context(), mustPlanSteps(t, l))

			if !errors.Is(err, fslink.ErrNetworkTarget) ||
				!strings.HasPrefix(err.Error(), "the account's folder "+l.Folder+" needs a home directory on a drive of this computer") {
				t.Errorf("Apply = %v; want fslink.ErrNetworkTarget, and what the account's folder needs", err)
			}
			if len(applied.Steps) != tt.steps {
				t.Errorf("the steps done are %q; want %d", lines(applied.Steps), tt.steps)
			}
			filetest.WantTree(t, l.Home, want)

			linkDir = fslink.LinkDir
			mustApply(t, mustPlanSteps(t, l))
			wantFilesKept(t, l.Home, want)
			wantShared(t, l)
		})
	}
}

func TestApply_LeavesNoEmptyFolderAfterAnotherSurprise(t *testing.T) {
	l := newHome(t)
	skills := filepath.Join(l.Main, "skills")
	moveTo(t, skills, filepath.Join(l.Home, "skills"))
	steps := mustPlanSteps(t, l)
	fileAt(t, skills, "mine")
	before := filetest.Tree(t, l.Home)

	applied, err := Apply(t.Context(), steps)

	if !errors.Is(err, fs.ErrExist) || len(applied.Steps) != 0 {
		t.Errorf("Apply = %q, %v; want no step, and fs.ErrExist", lines(applied.Steps), err)
	}
	filetest.WantTree(t, l.Home, before)
}

func TestApply_LeavesAnEmptyFolderThatALinkLeadsTo(t *testing.T) {
	l := newHome(t)
	moveTo(t, filepath.Join(l.Main, "skills"), filepath.Join(l.Home, "skills"))
	steps := mustPlanSteps(t, l)
	vartest.Set(t, &linkDir, func(link, target string) error {
		if filepath.Base(link) == "agents" {
			return fs.ErrPermission
		}
		return fslink.LinkDir(link, target)
	})

	applied, err := Apply(t.Context(), steps)

	if !errors.Is(err, fs.ErrPermission) || !reflect.DeepEqual(applied.Steps, steps[:3]) {
		t.Errorf("Apply = %q, %v; want %q, and fs.ErrPermission", lines(applied.Steps), err, lines(steps[:3]))
	}
	if got := filetest.Tree(t, l.Home)[".claude/skills"]; got != "a folder" {
		t.Errorf("the main account's skills is %q; want the folder that the account's leads to", got)
	}
}

func TestApply_LeavesAHistoryThatIsALink(t *testing.T) {
	l := newHome(t)
	setUp(t, l)
	path, kept := filepath.Join(l.Folder, historyFile), filepath.Join(l.Home, "kept.jsonl")
	filetest.Remove(t, path)
	fileAt(t, kept, "my own")
	fspermtest.Symlink(t, path, kept)
	before := filetest.Tree(t, l.Home)

	setup := mustPlan(t, l)
	mustApply(t, setup.Steps)

	if len(setup.Warnings) != 1 || !strings.Contains(setup.Warnings[0], path+" is not an ordinary file") {
		t.Errorf("Warnings = %q; want one about %s", setup.Warnings, path)
	}
	filetest.WantTree(t, l.Home, before)
}

func TestApply_MoveAsideLeavesALink(t *testing.T) {
	l := usedByHand(t)
	path, kept := filepath.Join(l.Folder, historyFile), filepath.Join(l.Home, "kept.jsonl")
	steps := slices.DeleteFunc(mustPlanSteps(t, l), func(step Step) bool { return step.Op != MoveAside })
	moveTo(t, path, kept)
	fspermtest.Symlink(t, path, kept)
	before := filetest.Tree(t, l.Home)

	applied, err := Apply(t.Context(), steps)

	if err == nil || !strings.Contains(err.Error(), path) || len(applied.Steps) != 0 {
		t.Errorf("Apply = %+v, %v; want no step, and an error that names %s", applied, err, path)
	}
	filetest.WantTree(t, l.Home, before)
}

// removers are the calls that can take a file away, write over one or change
// its attributes.
var removers = regexp.MustCompile(`(?i:remove|unlink|rmdir|delete|rename|trunc|writefile|copyfs|setfile|chmod)|^(Create|Apply)$`)

// The package works in people's folders, so what it removes with is all here,
// and nothing in it removes a folder with what is in it.
func TestPackage_RemovesWithTheseCallsAlone(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			where := name
			if function, ok := decl.(*ast.FuncDecl); ok {
				where = function.Name.Name
			}
			ast.Inspect(decl, func(node ast.Node) bool {
				if spec, ok := node.(*ast.ImportSpec); ok && spec.Path.Value == `"os/exec"` {
					t.Errorf("%s runs programs", name)
				}
				selector, ok := node.(*ast.SelectorExpr)
				if !ok || !removers.MatchString(selector.Sel.Name) {
					return true
				}
				if from, ok := selector.X.(*ast.Ident); ok {
					found = append(found, where+": "+from.Name+"."+selector.Sel.Name)
				} else {
					found = append(found, where+": "+selector.Sel.Name)
				}
				return true
			})
		}
	}
	slices.Sort(found)
	want := []string{
		"apply.go: fslink.RemoveName", "apply.go: os.Rename",
		"detachLink: fslink.RemoveLink", "keepDays: file.Apply", "removeLauncher: os.Remove",
		"rmdir: os.Chmod", "rmdir: os.Chmod", "rmdir: syscall.Rmdir", "rmdir: syscall.Rmdir", "rmdir: syscall.Rmdir",
		"takeBack: os.Remove", "writeNew: os.Remove",
	}
	if !slices.Equal(found, want) {
		t.Errorf("the package removes with %q; want %q", found, want)
	}
}
