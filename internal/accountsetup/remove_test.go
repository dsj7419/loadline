package accountsetup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// sharingHome is a home with an account that shares everything and has been
// used.
func sharingHome(t *testing.T) Layout {
	t.Helper()
	l := newHome(t)
	setUp(t, l)
	useAccount(t, l)
	fileAt(t, filepath.Join(l.Folder, historyFile+".unlinked-20260101-120000-A"), "account b's earlier prompts")
	return l
}

func mustPlanRemoval(t *testing.T, l Layout) Removal {
	t.Helper()
	removal, err := PlanRemoval(l, OSFS{})
	if err != nil {
		t.Fatalf("PlanRemoval: %v", err)
	}
	return removal
}

// firstSteps are the first n of steps.
func firstSteps(t *testing.T, steps []Step, n int) []Step {
	t.Helper()
	if len(steps) < n {
		t.Fatalf("there are %d steps; want at least %d", len(steps), n)
	}
	return steps[:n]
}

// removalSteps are the steps that take out all that an account in l shares.
func removalSteps(l Layout) []Step {
	var steps []Step
	for _, name := range SharedDirs {
		steps = append(steps, Step{Op: RemoveLink, Path: filepath.Join(l.Folder, name), Target: filepath.Join(l.Main, name)})
	}
	steps = append(steps, Step{Op: RemoveName, Path: filepath.Join(l.Folder, historyFile), Shared: filepath.Join(l.Main, historyFile)})
	for _, launcher := range Launchers(l) {
		steps = append(steps, Step{Op: RemoveFile, Path: launcher.Path, Content: launcher.Content, Kind: launcher.Kind})
	}
	return steps
}

// detached is home, a tree of l.Home, without what removalSteps take out.
func detached(l Layout, home map[string]string) map[string]string {
	want := map[string]string{}
	for name, is := range home {
		want[name] = is
	}
	for _, step := range removalSteps(l) {
		name, _ := filepath.Rel(l.Home, step.Path)
		delete(want, filepath.ToSlash(name))
	}
	return want
}

func TestPlanRemoval_TakesOutTheLinksAndTheLaunchersAlone(t *testing.T) {
	l := sharingHome(t)
	before := filetest.Tree(t, l.Home)

	removal := mustPlanRemoval(t, l)

	if want := (Removal{Steps: removalSteps(l)}); !reflect.DeepEqual(removal, want) {
		t.Fatalf("PlanRemoval = %+v; want %+v", removal, want)
	}
	filetest.WantTree(t, l.Home, before)
	if applied := mustApply(t, removal.Steps); !reflect.DeepEqual(applied, Applied{Steps: removal.Steps}) {
		t.Errorf("Apply = %+v; want every step", applied)
	}
	filetest.WantTree(t, l.Home, detached(l, before))
	if again := mustPlanRemoval(t, l); !reflect.DeepEqual(again, Removal{}) {
		t.Errorf("planned again: %+v; want nothing", again)
	}
	if found, err := Ties(l, nil, OSFS{}); !reflect.DeepEqual(found, Connections{}) || err != nil {
		t.Errorf("Ties = %q, %v; want none", found, err)
	}
}

// Whatever a removal was stopped after, the next one finishes it, and adding the
// account again shares everything again.
func TestPlanRemoval_GoesOnFromAnyStep(t *testing.T) {
	steps := len(removalSteps(sharingHome(t)))
	for done := range steps + 1 {
		t.Run(fmt.Sprintf("stopped after %d steps", done), func(t *testing.T) {
			l := sharingHome(t)
			before := filetest.Tree(t, l.Home)
			mustApply(t, firstSteps(t, mustPlanRemoval(t, l).Steps, done))

			mustApply(t, mustPlanRemoval(t, l).Steps)

			filetest.WantTree(t, l.Home, detached(l, before))

			l = sharingHome(t)
			before = filetest.Tree(t, l.Home)
			mustApply(t, firstSteps(t, mustPlanRemoval(t, l).Steps, done))
			mustApply(t, mustPlanSteps(t, l))
			filetest.WantTree(t, l.Home, before)
			wantShared(t, l)
		})
	}
}

// A step that renames a file before it removes it can stop in between. The next
// run knows the file by its new name.
func TestPlanRemoval_FinishesAStepThatStoppedHalfway(t *testing.T) {
	stopped := errors.New("stopped")
	names := []string{historyFile}
	for _, launcher := range Launchers(sharingHome(t)) {
		names = append(names, filepath.Base(launcher.Path))
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			l := sharingHome(t)
			before := filetest.Tree(t, l.Home)
			var want string
			replace(t, &rename, func(from, to string) error {
				err := os.Rename(from, to)
				if err == nil && filepath.Base(from) == name {
					want = from + " stays as it is: stopped"
					return &os.LinkError{Op: "rename", Old: from, New: to, Err: stopped}
				}
				return err
			})

			if _, err := Apply(t.Context(), mustPlanRemoval(t, l).Steps); !errors.Is(err, stopped) || err.Error() != want {
				t.Fatalf("Apply = %v; want %q", err, want)
			}
			halfway := filetest.Tree(t, l.Home)
			for path := range detached(l, before) {
				if halfway[path] != before[path] {
					t.Errorf("%s was %q and is %q now", path, before[path], halfway[path])
				}
			}

			rename = os.Rename
			mustApply(t, mustPlanRemoval(t, l).Steps)
			filetest.WantTree(t, l.Home, detached(l, before))
		})
	}
}

// What a stopped run of add leaves under a temporary name goes as well: a name
// of the shared history and a whole launcher. So does a name that the shared
// history got when the account's own was to be moved, and was linked in that
// moment. Anything else that is called so is left alone.
func TestPlanRemoval_TakesOutWhatAnotherRunLeft(t *testing.T) {
	l := sharingHome(t)
	want := detached(l, filetest.Tree(t, l.Home))
	launcher := Launchers(l)[0]
	for _, name := range []string{".history.jsonl.loadline-A.tmp", backupPrefix + "20260102-030405-A"} {
		if err := os.Link(filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, name)); err != nil {
			t.Fatal(err)
		}
	}
	fileAt(t, filepath.Join(l.Bin, "."+filepath.Base(launcher.Path)+".loadline-A.tmp"), string(launcher.Content))
	comment := map[LauncherKind]string{CmdLauncher: "rem my notes\r\n", ShLauncher: "# my notes\n"}[launcher.Kind]
	mine := map[string]string{
		filepath.Join(l.Folder, ".history.jsonl.loadline-B.tmp"):                     "a prompt",
		filepath.Join(l.Folder, backupPrefix+"20260102-030405-B"):                    "a prompt",
		filepath.Join(l.Bin, "."+filepath.Base(launcher.Path)+".loadline-B.tmp"):     "mine",
		filepath.Join(l.Bin, "."+filepath.Base(launcher.Path)+".loadline-D.tmp"):     string(launcher.Content) + comment,
		filepath.Join(l.Bin, "."+filepath.Base(launcher.Path)+".loadline-C.tmp.old"): string(launcher.Content),
	}
	for path, content := range mine {
		fileAt(t, path, content)
		name, _ := filepath.Rel(l.Home, path)
		want[filepath.ToSlash(name)] = filetest.FileOf(content)
	}
	if err := os.Link(filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, "my-prompts.jsonl")); err != nil {
		t.Fatal(err)
	}
	want[".claude-b/my-prompts.jsonl"] = want[".claude/"+historyFile]
	replace(t, &rename, func(from, to string) error {
		if strings.HasSuffix(from, ".tmp") {
			t.Errorf("%s got another temporary name", from)
		}
		return os.Rename(from, to)
	})

	mustApply(t, mustPlanRemoval(t, l).Steps)

	filetest.WantTree(t, l.Home, want)
}

// In each of these homes something stands where a link belongs, and it stays. It
// is told of in words that are true of it, and nobody who follows them loses
// anything.
func TestPlanRemoval_LeavesWhatIsNoLinkToTheMainAccount(t *testing.T) {
	for _, tt := range []struct {
		name string
		// make puts something in the place of skills, account, whose link would
		// lead to main.
		make    func(t *testing.T, l Layout, account, main string)
		problem string
	}{
		{"a folder with files", func(t *testing.T, _ Layout, account, _ string) {
			t.Helper()
			fileAt(t, filepath.Join(account, "winch.md"), "mine")
			fileAt(t, filepath.Join(account, "anchor.md"), "mine")
		}, "is a folder that holds anchor.md, and not a link to MAIN, so Loadline leaves it. Move it aside and re-run."},
		{"a folder with one file", func(t *testing.T, _ Layout, account, _ string) {
			t.Helper()
			fileAt(t, filepath.Join(account, "winch.md"), "mine")
		}, "is a folder that holds winch.md, and not a link to MAIN, so Loadline leaves it. Move it aside and re-run."},
		{"a file", func(t *testing.T, _ Layout, account, _ string) {
			t.Helper()
			fileAt(t, account, "mine")
		}, "is a file, and not a link to MAIN, so Loadline leaves it. Move it aside and re-run."},
		{"a link elsewhere", func(t *testing.T, l Layout, account, _ string) {
			t.Helper()
			folderAt(t, filepath.Join(l.Home, "other"))
			linkAt(t, account, filepath.Join(l.Home, "other"))
		}, "is a link that does not lead to MAIN, so Loadline leaves it. Move it aside and re-run."},
		{"a link that leads nowhere", func(t *testing.T, l Layout, account, _ string) {
			t.Helper()
			folderAt(t, filepath.Join(l.Home, "other"))
			linkAt(t, account, filepath.Join(l.Home, "other"))
			filetest.Remove(t, filepath.Join(l.Home, "other"))
		}, "is a link that does not lead to MAIN, so Loadline leaves it. Move it aside and re-run."},
		{"the folder that the main account's leads to", func(t *testing.T, _ Layout, account, main string) {
			t.Helper()
			moveTo(t, main, account)
			linkAt(t, main, account)
		}, "is the folder that MAIN leads to, so files of the main account are in it, and Loadline leaves both. " +
			"To take the account apart from the main one, put this folder in the place of that link, and re-run."},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := sharingHome(t)
			account, main := filepath.Join(l.Folder, "skills"), filepath.Join(l.Main, "skills")
			filetest.Remove(t, account)
			tt.make(t, l, account, main)
			before := filetest.Tree(t, l.Home)

			removal := mustPlanRemoval(t, l)

			want := Removal{
				Steps:     removalSteps(l)[1:],
				Conflicts: []Conflict{{Path: account, Problem: strings.ReplaceAll(tt.problem, "MAIN", main)}},
			}
			if !reflect.DeepEqual(removal, want) {
				t.Errorf("PlanRemoval = %+v; want %+v", removal, want)
			}
			mustApply(t, removal.Steps)
			kept := detached(l, before)
			for path, was := range before {
				if path == ".claude-b/skills" || strings.HasPrefix(path, ".claude-b/skills/") {
					kept[path] = was
				}
			}
			filetest.WantTree(t, l.Home, kept)
		})
	}
}

// A run of add can stop between making a folder and making it a link, and then
// the folder is empty. Nothing in it leads anywhere.
func TestPlanRemoval_LeavesAnEmptyFolderWithAWarning(t *testing.T) {
	l := sharingHome(t)
	account := filepath.Join(l.Folder, "projects")
	filetest.Remove(t, account)
	folderAt(t, account)

	removal := mustPlanRemoval(t, l)

	want := Removal{
		Steps:    slices.DeleteFunc(removalSteps(l), func(step Step) bool { return step.Path == account }),
		Warnings: []string{account + " is an empty folder and no link. Loadline leaves it."},
	}
	if !reflect.DeepEqual(removal, want) {
		t.Errorf("PlanRemoval = %+v; want %+v", removal, want)
	}
}

func TestPlanRemoval_LeavesALinkThatCannotBeFollowed(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	path, main := filepath.Join(l.Folder, "plugins"), filepath.Join(l.Main, "plugins")
	// What cannot be looked at can lead elsewhere, whatever path the link holds.
	for _, target := range []string{filepath.Join(l.Home, "other"), main} {
		f.link(path, target)
		f.change(path, func(e *fakeEntry) { e.followErr = errors.New("refused") })

		removal, err := PlanRemoval(l, f)

		want := []Conflict{{Path: path, Problem: "is a link that cannot be followed to " + main + " (refused), so Loadline leaves it. Move it aside and re-run."}}
		if err != nil || !reflect.DeepEqual(removal.Conflicts, want) || len(about(removal.Steps, l.Folder, "plugins")) > 0 {
			t.Errorf("with the target %s, PlanRemoval = %+v, %v; want the conflict %+v", target, removal, err, want)
		}
	}
}

// The main account can reach its files through the links in the account's folder,
// from any depth in its own. Then the link stays.
func TestPlanRemoval_LeavesWhatTheMainAccountGoesThrough(t *testing.T) {
	for name, make := range map[string]func(f *fakeFS, l Layout) (from string){
		"from the folder itself": func(f *fakeFS, l Layout) string {
			from := filepath.Join(l.Main, "plugins")
			f.link(from, filepath.Join(l.Folder, "plugins"))
			f.link(filepath.Join(l.Folder, "plugins"), filepath.Join(l.Home, "big"))
			return from
		},
		"from deep in another one": func(f *fakeFS, l Layout) string {
			f.link(filepath.Join(l.Main, "plugins"), filepath.Join(l.Home, "big"))
			from := filepath.Join(l.Main, "skills", "mine")
			f.link(from, filepath.Join(l.Folder, "plugins"))
			return from
		},
		"from a history": func(f *fakeFS, l Layout) string {
			f.file(filepath.Join(l.Home, "prompts"), "prompts")
			from := filepath.Join(l.Main, historyFile)
			f.link(from, filepath.Join(l.Folder, historyFile))
			f.link(filepath.Join(l.Folder, historyFile), filepath.Join(l.Home, "prompts"))
			return from
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.share(l)
			f.folder(filepath.Join(l.Home, "big"))
			from := make(f, l)

			removal, err := PlanRemoval(l, f)

			path, to := filepath.Join(l.Folder, "plugins"), filepath.Join(l.Home, "big")
			if filepath.Base(from) == historyFile {
				path, to = filepath.Join(l.Folder, historyFile), filepath.Join(l.Home, "prompts")
			}
			want := []Conflict{{Path: path, Problem: fmt.Sprintf("is on the way from %s to %s, so the main account would lose that, and Loadline leaves the link. "+
				"Let %s lead to %s itself, and re-run.", from, to, from, to)}}
			if err != nil || !reflect.DeepEqual(removal.Conflicts, want) || len(about(removal.Steps, l.Folder, filepath.Base(path))) > 0 {
				t.Errorf("PlanRemoval = %+v, %v; want the conflict %+v", removal, err, want)
			}
		})
	}
}

// A link that the system follows and Loadline cannot is one that could go
// through anything.
func TestPlanRemoval_StopsWhereItCannotTellWhereTheMainAccountGoes(t *testing.T) {
	refused := errors.New("refused")
	f, l := fakeHome(t)
	f.share(l)
	odd := filepath.Join(l.Main, "odd")
	f.link(odd, filepath.Join(l.Home, "big"))
	f.folder(filepath.Join(l.Home, "big"))
	f.change(odd, func(e *fakeEntry) { e.targetErr = refused })
	if removal, err := PlanRemoval(l, f); !errors.Is(err, refused) || !strings.Contains(err.Error(), odd) || !reflect.DeepEqual(removal, Removal{}) {
		t.Errorf("PlanRemoval = %+v, %v; want the error alone, with the link %s", removal, err, odd)
	}

	// Nobody can follow this one, so it is no way to anything.
	f.change(odd, func(e *fakeEntry) { e.followErr = refused })
	if removal, err := PlanRemoval(l, f); err != nil || !reflect.DeepEqual(removal, Removal{Steps: removalSteps(l)}) {
		t.Errorf("with a link that nobody can follow, PlanRemoval = %+v, %v; want every step", removal, err)
	}
}

// Plan can have given the account a short time for the transcripts that it
// shared. It goes for the account's own ones afterwards.
func TestPlanRemoval_TellsOfAShortRetentionTimeThatStays(t *testing.T) {
	for settings, days := range map[string]string{
		`{"cleanupPeriodDays": 7}`: "7", `{"cleanupPeriodDays": 29}`: "29",
		`{"cleanupPeriodDays": 30}`: "", `{"cleanupPeriodDays": 365}`: "", `{}`: "", noSettings: "", `{`: "", `{"cleanupPeriodDays": "7"}`: "",
	} {
		f, l := fakeHome(t)
		f.share(l)
		own := filepath.Join(l.Folder, settingsName)
		putSettings(f, own, settings)

		removal, err := PlanRemoval(l, f)

		want := Removal{Steps: removalSteps(l)}
		if days != "" {
			want.Notes = []string{own + " sets cleanupPeriodDays to " + days + ", and that stays: Claude Code deletes the account's own transcripts after " + days +
				" days, which would be 30 without it. Change it there to keep them longer."}
		}
		if err != nil || !reflect.DeepEqual(removal, want) {
			t.Errorf("with %s, PlanRemoval = %+v, %v; want %+v", settings, removal, err, want)
		}
	}
}

func TestPlanRemoval_LeavesAHistoryOfTheAccountsOwn(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, l Layout, path string){
		"a file of its own": func(t *testing.T, _ Layout, path string) {
			t.Helper()
			fileAt(t, path, "account b's prompts")
		},
		"the same prompts in another file": func(t *testing.T, l Layout, path string) {
			t.Helper()
			fileAt(t, path, strings.TrimPrefix(filetest.Tree(t, l.Main)[historyFile], filetest.FileOf("")))
		},
		"a folder": func(t *testing.T, _ Layout, path string) { t.Helper(); folderAt(t, path) },
		"none":     func(*testing.T, Layout, string) {},
		"no main one": func(t *testing.T, l Layout, path string) {
			t.Helper()
			moveTo(t, filepath.Join(l.Main, historyFile), path)
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := sharingHome(t)
			path := filepath.Join(l.Folder, historyFile)
			filetest.Remove(t, path)
			make(t, l, path)
			is := filetest.Tree(t, l.Folder)[historyFile]

			removal := mustPlanRemoval(t, l)

			if len(about(removal.Steps, l.Folder, historyFile)) != 0 || len(removal.Conflicts) != 0 {
				t.Errorf("PlanRemoval = %+v; want nothing about the history", removal)
			}
			mustApply(t, removal.Steps)
			if got := filetest.Tree(t, l.Folder)[historyFile]; got != is {
				t.Errorf("the history is %q now; want %q", got, is)
			}
		})
	}
}

func TestPlanRemoval_TakesOutAHistoryThatIsALinkToTheMainOne(t *testing.T) {
	l := sharingHome(t)
	path, main := filepath.Join(l.Folder, historyFile), filepath.Join(l.Main, historyFile)
	filetest.Remove(t, path)
	fspermtest.Symlink(t, path, main)
	before := filetest.Tree(t, l.Home)

	removal := mustPlanRemoval(t, l)

	if want := []Step{{Op: RemoveLink, Path: path, Target: main}}; !reflect.DeepEqual(about(removal.Steps, l.Folder, historyFile), want) {
		t.Errorf("PlanRemoval = %+v; want %+v", removal.Steps, want)
	}
	mustApply(t, removal.Steps)
	filetest.WantTree(t, l.Home, detached(l, before))
}

func TestPlanRemoval_LeavesAHistoryThatIsALinkElsewhere(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	path, other := filepath.Join(l.Folder, historyFile), filepath.Join(l.Home, "prompts.jsonl")
	f.file(other, "mine")
	f.link(path, other)

	removal, err := PlanRemoval(l, f)

	if err != nil || len(about(removal.Steps, l.Folder, historyFile)) > 0 || len(removal.Steps) == 0 {
		t.Errorf("PlanRemoval = %+v, %v; want the other steps alone", removal, err)
	}
}

// The main account's folder can be on a drive that is not there. A link that
// holds its path is still one that Loadline made.
func TestPlanRemoval_KnowsItsLinksWithoutTheMainAccount(t *testing.T) {
	l := sharingHome(t)
	moveTo(t, l.Main, filepath.Join(l.Home, "kept"))

	removal := mustPlanRemoval(t, l)

	want := slices.DeleteFunc(removalSteps(l), func(step Step) bool { return step.Op == RemoveName })
	if !reflect.DeepEqual(removal, Removal{Steps: want}) {
		t.Errorf("PlanRemoval = %+v; want the steps %+v", removal, want)
	}
	mustApply(t, removal.Steps)
}

func TestPlanRemoval_WithoutTheAccountsFolder(t *testing.T) {
	l := newHome(t)

	removal := mustPlanRemoval(t, l)

	if want := (Removal{Steps: removalSteps(l)[len(SharedDirs)+1:]}); !reflect.DeepEqual(removal, want) {
		t.Errorf("PlanRemoval = %+v; want the launchers alone, %+v", removal, want)
	}
	l.Bin = ""
	if removal := mustPlanRemoval(t, l); !reflect.DeepEqual(removal, Removal{}) {
		t.Errorf("without launchers, PlanRemoval = %+v; want nothing", removal)
	}
}

// Where the folder is not one of the account's own, the links in it are not
// either.
func TestPlanRemoval_RefusesAFolderThatIsNotTheAccountsOwn(t *testing.T) {
	for _, tt := range []struct {
		name string
		make func(t *testing.T, l Layout)
		want string
	}{
		{"a link to the main one", func(t *testing.T, l Layout) {
			t.Helper()
			moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
			linkAt(t, l.Folder, l.Main)
		}, "FOLDER leads to MAIN, the main account's folder. Nothing was changed"},
		{"the folder that the main one leads to", func(t *testing.T, l Layout) {
			t.Helper()
			moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
			moveTo(t, l.Main, l.Folder)
			linkAt(t, l.Main, l.Folder)
		}, "FOLDER leads to MAIN, the main account's folder. Nothing was changed"},
		{"a link to another account's", func(t *testing.T, l Layout) {
			t.Helper()
			moveTo(t, l.Folder, l.Main+"-c")
			linkAt(t, l.Folder, l.Main+"-c")
		}, "FOLDER is a link, and what it leads to can be another account's: the account's folder itself belongs there. Nothing was changed"},
		{"a file", func(t *testing.T, l Layout) {
			t.Helper()
			moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
			fileAt(t, l.Folder, "mine")
		}, "FOLDER is not a folder. Nothing was changed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := sharingHome(t)
			tt.make(t, l)

			removal, err := PlanRemoval(l, OSFS{})

			want := strings.NewReplacer("FOLDER", l.Folder, "MAIN", l.Main).Replace(tt.want)
			if err == nil || err.Error() != want || !reflect.DeepEqual(removal, Removal{}) {
				t.Errorf("PlanRemoval = %+v, %v; want nothing, and %q", removal, err, want)
			}
		})
	}
}

func TestPlanRemoval_StopsAtWhatItCannotLookAt(t *testing.T) {
	refused := errors.New("refused")
	for _, at := range []func(l Layout) string{
		func(l Layout) string { return l.Folder },
		func(l Layout) string { return filepath.Join(l.Folder, "projects") },
		func(l Layout) string { return filepath.Join(l.Folder, historyFile) },
	} {
		f, l := fakeHome(t)
		f.share(l)
		f.change(at(l), func(e *fakeEntry) { e.inspectErr = refused })
		if removal, err := PlanRemoval(l, f); !errors.Is(err, refused) || !reflect.DeepEqual(removal, Removal{}) {
			t.Errorf("%s cannot be looked at: PlanRemoval = %+v, %v; want the error alone", at(l), removal, err)
		}
	}
}

func TestPlanRemoval_LeavesALauncherThatIsNotLoadlines(t *testing.T) {
	refused := errors.New("refused")
	for name, tt := range map[string]struct {
		put  func(f *fakeFS, path string, content []byte)
		says string
	}{
		"other content": {func(f *fakeFS, path string, _ []byte) { f.file(path, "mine") }, " is not as Loadline writes it; leaving it alone"},
		"a comment of the user's own": {func(f *fakeFS, path string, content []byte) {
			f.file(path, string(content)+map[bool]string{true: "rem ", false: "# "}[strings.HasSuffix(path, ".cmd")]+"my notes\n")
		}, " is not as Loadline writes it; leaving it alone"},
		"a comment that can do something": {func(f *fakeFS, path string, content []byte) {
			f.file(path, string(content)+"rem 100% mine\n")
		}, " is not as Loadline writes it; leaving it alone"},
		"a link": {func(f *fakeFS, path string, content []byte) {
			f.file(path+".kept", string(content))
			f.link(path, path+".kept")
		}, " is not as Loadline writes it; leaving it alone"},
		"a folder": {func(f *fakeFS, path string, _ []byte) { f.folder(path) }, " is not as Loadline writes it; leaving it alone"},
		"unreadable": {func(f *fakeFS, path string, content []byte) {
			f.file(path, string(content))
			f.change(path, func(e *fakeEntry) { e.readErr = refused })
		}, " cannot be read (refused); leaving it alone"},
	} {
		t.Run(name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.share(l)
			launcher := Launchers(l)[0]
			tt.put(f, launcher.Path, launcher.Content)

			removal, err := PlanRemoval(l, f)

			want := Removal{
				Steps:    slices.DeleteFunc(removalSteps(l), func(step Step) bool { return step.Path == launcher.Path }),
				Warnings: []string{launcher.Path + tt.says},
			}
			if err != nil || !reflect.DeepEqual(removal, want) {
				t.Errorf("PlanRemoval = %+v, %v; want %+v", removal, err, want)
			}
		})
	}
}

// The launchers that people made before Loadline did are taken for its own.
func TestPlanRemoval_TakesOutALauncherOfTheOlderForm(t *testing.T) {
	f, l := fakeHome(t)
	l.Windows = true
	f.launchers(l)
	for _, launcher := range Launchers(l) {
		f.file(launcher.Path, strings.NewReplacer(
			`%USERPROFILE%\.local\bin\claude.exe`, `%~dp0claude.exe`,
			`$USERPROFILE\\.local\\bin\\claude.exe`, `$(dirname "$0")/claude.exe`,
		).Replace(string(launcher.Content)))
	}

	want := removalSteps(l)[len(SharedDirs)+1:]
	if removal, err := PlanRemoval(l, f); err != nil || !reflect.DeepEqual(removal.Steps, want) || removal.Warnings != nil {
		t.Errorf("PlanRemoval = %+v, %v; want the steps %+v", removal, err, want)
	}

	// With the comments that such launchers have, and with either end of a line.
	batch, script := launcherFile(t, "reference-shaped/claude-b.cmd"), launcherFile(t, "reference-shaped/claude-b")
	f.file(want[0].Path, strings.ReplaceAll(batch, ".\n", ".\r\n"))
	f.file(want[1].Path, script)
	if removal, err := PlanRemoval(l, f); err != nil || !reflect.DeepEqual(removal.Steps, want) || removal.Warnings != nil {
		t.Errorf("with other comments, PlanRemoval = %+v, %v; want the steps %+v", removal, err, want)
	}
}

// The user has time to answer a question between the plan and the steps. A step
// that finds something else than the plan did removes nothing.
func TestApply_LooksAgainBeforeItRemoves(t *testing.T) {
	for _, tt := range []struct {
		name string
		op   Op
		// change is what happens after the plan was made.
		change func(t *testing.T, l Layout, path string)
	}{
		{"a folder with files took the link's place", RemoveLink, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			fileAt(t, filepath.Join(path, "SKILL.md"), "mine")
		}},
		{"an empty folder took the link's place", RemoveLink, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			folderAt(t, path)
		}},
		{"a file took the link's place", RemoveLink, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			fileAt(t, path, "mine")
		}},
		{"the link leads elsewhere", RemoveLink, func(t *testing.T, l Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			folderAt(t, filepath.Join(l.Home, "other"))
			linkAt(t, path, filepath.Join(l.Home, "other"))
		}},
		{"the link is gone", RemoveLink, func(t *testing.T, _ Layout, path string) { t.Helper(); filetest.Remove(t, path) }},
		{"the main account goes through it", RemoveLink, func(t *testing.T, l Layout, path string) {
			t.Helper()
			linkAt(t, filepath.Join(l.Main, "mine"), path)
		}},
		{"the account has a history of its own", RemoveName, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			replaceBy(t, path, "account b's prompts")
		}},
		{"the main account's history is another file", RemoveName, func(t *testing.T, l Layout, _ string) {
			t.Helper()
			replaceBy(t, filepath.Join(l.Main, historyFile), "the main account's prompts")
		}},
		{"the main account's history is gone", RemoveName, func(t *testing.T, l Layout, _ string) {
			t.Helper()
			filetest.Remove(t, filepath.Join(l.Main, historyFile))
		}},
		{"a folder took the history's place", RemoveName, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			folderAt(t, path)
		}},
		{"the launcher was edited", RemoveFile, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			appendTo(t, path, "echo mine\n")
		}},
		{"the launcher has a note of the user's", RemoveFile, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			appendTo(t, path, map[bool]string{true: "rem ", false: "# "}[strings.HasSuffix(path, ".cmd")]+"my notes\n")
		}},
		{"a folder took the launcher's place", RemoveFile, func(t *testing.T, _ Layout, path string) {
			t.Helper()
			filetest.Remove(t, path)
			fileAt(t, filepath.Join(path, "mine"), "mine")
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := sharingHome(t)
			steps := mustPlanRemoval(t, l).Steps
			at := slices.IndexFunc(steps, func(step Step) bool { return step.Op == tt.op })
			if at < 0 {
				t.Fatalf("PlanRemoval has no such step: %q", lines(steps))
			}
			step := steps[at]
			tt.change(t, l, step.Path)
			before := filetest.Tree(t, l.Home)

			applied, err := Apply(t.Context(), []Step{step})

			if err == nil || !strings.Contains(err.Error(), step.Path) || len(applied.Steps) != 0 {
				t.Errorf("Apply = %+v, %v; want no step, and an error that names %s", applied, err, step.Path)
			}
			filetest.WantTree(t, l.Home, before)
		})
	}
}

// The links in another folder are another account's, and the names there too.
func TestApply_RemovesNothingFromAFolderThatIsNotTheAccounts(t *testing.T) {
	for _, op := range []Op{RemoveLink, RemoveName} {
		for name, take := range map[string]func(t *testing.T, l Layout){
			"another account's took its place": func(t *testing.T, l Layout) {
				t.Helper()
				moveTo(t, l.Folder, l.Main+"-c")
				linkAt(t, l.Folder, l.Main+"-c")
			},
			"the main one took its place": func(t *testing.T, l Layout) {
				t.Helper()
				moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
				linkAt(t, l.Folder, l.Main)
			},
		} {
			t.Run(fmt.Sprintf("%d, %s", op, name), func(t *testing.T) {
				l := sharingHome(t)
				steps := slices.DeleteFunc(mustPlanRemoval(t, l).Steps, func(step Step) bool { return step.Op != op })
				take(t, l)
				before := filetest.Tree(t, l.Home)

				applied, err := Apply(t.Context(), steps)

				if len(steps) == 0 || err == nil || !strings.HasPrefix(err.Error(), l.Folder+" ") || len(applied.Steps) != 0 {
					t.Errorf("Apply = %+v, %v; want no step, and an error about %s", applied, err, l.Folder)
				}
				filetest.WantTree(t, l.Home, before)
			})
		}
	}
}

// The user can have given a launcher another name, somewhere else.
func TestApply_TakesALauncherOfSeveralNamesByItsNameAlone(t *testing.T) {
	l := sharingHome(t)
	steps := about(mustPlanRemoval(t, l).Steps, l.Bin, filepath.Base(Launchers(l)[0].Path))
	if len(steps) != 1 {
		t.Fatalf("the steps for the launcher are %+v; want one", steps)
	}
	mine := filepath.Join(l.Home, "mine")
	if err := os.Link(steps[0].Path, mine); err != nil {
		t.Fatal(err)
	}
	taken := 0
	replace(t, &removeName, func(path string) error { taken++; return fslink.RemoveName(path) })

	mustApply(t, steps)

	is := filetest.Tree(t, l.Home)
	if taken != 1 || is["mine"] != filetest.FileOf(string(steps[0].Content)) || is[".local/bin/"+filepath.Base(steps[0].Path)] != "" {
		t.Errorf("RemoveName was called %d times, and the home is\n%v\nwant once, and the other name alone", taken, is)
	}
}

// Another program can put a file there right after the step has looked. The file
// then has another name, and is not removed. The error gives the name.
func TestApply_KeepsAFileThatCameAtTheLastMoment(t *testing.T) {
	for _, op := range []Op{RemoveName, RemoveFile} {
		t.Run(lines([]Step{{Op: op, Path: "it"}})[0], func(t *testing.T) {
			l := sharingHome(t)
			steps := mustPlanRemoval(t, l).Steps
			at := slices.IndexFunc(steps, func(step Step) bool { return step.Op == op })
			if at < 0 {
				t.Fatalf("PlanRemoval has no such step: %q", lines(steps))
			}
			step := steps[at]
			main := filetest.Tree(t, l.Main)
			replace(t, &rename, func(from, to string) error {
				replaceBy(t, from, "mine")
				return os.Rename(from, to)
			})

			applied, err := Apply(t.Context(), []Step{step})

			if err == nil || len(applied.Steps) != 0 {
				t.Fatalf("Apply = %+v, %v; want no step, and an error", applied, err)
			}
			name := regexp.MustCompile(regexp.QuoteMeta("."+filepath.Base(step.Path)) + `\.loadline-[A-Z2-7]{26}\.tmp`).FindString(err.Error())
			if got := filetest.Tree(t, filepath.Dir(step.Path))[name]; name == "" || got != filetest.FileOf("mine") {
				t.Errorf("the error is %q, and the file it names is %q; want the other program's", err, got)
			}
			filetest.WantTree(t, l.Main, main)
		})
	}
}

// A program that writes the main history anew takes its name from the file, and
// then the account's folder has the only name of the earlier prompts.
func TestApply_KeepsTheOnlyNameOfAHistory(t *testing.T) {
	l := sharingHome(t)
	steps := about(mustPlanRemoval(t, l).Steps, l.Folder, historyFile)
	prompts := filetest.Tree(t, l.Main)[historyFile]
	replace(t, &removeName, func(path string) error {
		replaceBy(t, filepath.Join(l.Main, historyFile), "other prompts")
		return fslink.RemoveName(path)
	})

	_, err := Apply(t.Context(), steps)

	if !errors.Is(err, fslink.ErrOnlyName) {
		t.Errorf("Apply = %v; want fslink.ErrOnlyName", err)
	}
	kept := false
	for name, is := range filetest.Tree(t, l.Folder) {
		kept = kept || is == prompts && err != nil && strings.Contains(err.Error(), name)
	}
	if !kept {
		t.Errorf("Apply = %v; want it to name the file that has the earlier prompts, in\n%v", err, filetest.Tree(t, l.Folder))
	}
}

// Whoever is told that nothing leads from one folder into the other any more can
// delete the account's. So everything that does is found, at any depth.
func TestTies(t *testing.T) {
	for _, tt := range []struct {
		name string
		make func(t *testing.T, l Layout)
		// want has FOLDER and MAIN for the two folders.
		want []string
	}{
		{"none", func(*testing.T, Layout) {}, nil},
		{"a link into the main folder", func(t *testing.T, l Layout) {
			t.Helper()
			folderAt(t, filepath.Join(l.Folder, "notes", "old"))
			linkAt(t, filepath.Join(l.Folder, "notes", "old", "all"), filepath.Join(l.Main, "projects", "harbor-api"))
		}, []string{"FOLDER/notes/old/all leads to MAIN/projects/harbor-api"}},
		{"a link to the main folder itself", func(t *testing.T, l Layout) {
			t.Helper()
			linkAt(t, filepath.Join(l.Folder, "main"), l.Main)
		}, []string{"FOLDER/main leads to MAIN"}},
		{"a link that leads nowhere in the main folder any more", func(t *testing.T, l Layout) {
			t.Helper()
			folderAt(t, filepath.Join(l.Main, "gone"))
			linkAt(t, filepath.Join(l.Folder, "gone"), filepath.Join(l.Main, "gone"))
			filetest.Remove(t, filepath.Join(l.Main, "gone"))
		}, []string{"FOLDER/gone leads to MAIN/gone"}},
		{"a link from the main folder", func(t *testing.T, l Layout) {
			t.Helper()
			folderAt(t, filepath.Join(l.Folder, "mine"))
			linkAt(t, filepath.Join(l.Main, "projects", "harbor-api", "mine"), filepath.Join(l.Folder, "mine"))
		}, []string{"MAIN/projects/harbor-api/mine leads to FOLDER/mine"}},
		{"a link that goes on from the main folder", func(t *testing.T, l Layout) {
			t.Helper()
			folderAt(t, filepath.Join(l.Home, "big"))
			linkAt(t, filepath.Join(l.Main, "store"), filepath.Join(l.Home, "big"))
			linkAt(t, filepath.Join(l.Folder, "notes"), filepath.Join(l.Main, "store"))
		}, []string{"FOLDER/notes leads to MAIN/store, and from there to HOME/big"}},
		{"a link that comes by the account's folder", func(t *testing.T, l Layout) {
			t.Helper()
			folderAt(t, filepath.Join(l.Home, "big"))
			linkAt(t, filepath.Join(l.Folder, "store"), filepath.Join(l.Home, "big"))
			linkAt(t, filepath.Join(l.Home, "hub"), filepath.Join(l.Folder, "store"))
			linkAt(t, filepath.Join(l.Main, "mine"), filepath.Join(l.Home, "hub"))
		}, []string{"MAIN/mine leads to FOLDER/store, and from there to HOME/big"}},
		{"the main folder is in the account's", func(t *testing.T, l Layout) {
			t.Helper()
			moveTo(t, l.Main, filepath.Join(l.Folder, "main"))
			linkAt(t, l.Main, filepath.Join(l.Folder, "main"))
		}, []string{"MAIN leads to FOLDER/main"}},
		{"links elsewhere, and to a folder with a longer name", func(t *testing.T, l Layout) {
			t.Helper()
			folderAt(t, l.Main+"-c")
			linkAt(t, filepath.Join(l.Folder, "other"), l.Main+"-c")
			linkAt(t, filepath.Join(l.Main, "other"), l.Main+"-c")
			linkAt(t, filepath.Join(l.Folder, "inside"), filepath.Join(l.Folder, "todos"))
		}, nil},
		{"one file with a name in both", func(t *testing.T, l Layout) {
			t.Helper()
			filetest.Remove(t, filepath.Join(l.Folder, settingsName))
			if err := os.Link(filepath.Join(l.Main, settingsName), filepath.Join(l.Folder, settingsName)); err != nil {
				t.Fatal(err)
			}
		}, []string{"FOLDER/settings.json is the same file as MAIN/settings.json"}},
		{"another name of the shared history", func(t *testing.T, l Layout) {
			t.Helper()
			if err := os.Link(filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, "my-prompts.jsonl")); err != nil {
				t.Fatal(err)
			}
		}, []string{"FOLDER/my-prompts.jsonl is the same file as MAIN/history.jsonl"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := sharingHome(t)
			mustApply(t, mustPlanRemoval(t, l).Steps)
			// Not the folder's own links, or the test proves nothing.
			if len(removalSteps(l)) == 0 || strings.Contains(filetest.Tree(t, l.Folder)["skills"], "link") {
				t.Fatal("the links are still there")
			}
			tt.make(t, l)

			got, err := Ties(l, nil, OSFS{})

			var want []string
			for _, tie := range tt.want {
				want = append(want, strings.NewReplacer("FOLDER", l.Folder, "MAIN", l.Main, "HOME", l.Home, "/", string(filepath.Separator)).Replace(tie))
			}
			if err != nil || !slices.Equal(got.Ties, want) {
				t.Errorf("Ties = %q, %v; want %q", got, err, want)
			}
		})
	}
}

// Loadline does not search the folders of somebody's own that the main account
// leads to, so it says which they are.
func TestTies_NamesTheFoldersThatItDoesNotSearch(t *testing.T) {
	l := sharingHome(t)
	mustApply(t, mustPlanRemoval(t, l).Steps)
	elsewhere := filepath.Join(l.Home, "dotfiles")
	gone := filepath.Join(l.Home, "gone", "below")
	for _, folder := range []string{elsewhere, gone, filepath.Join(l.Main, "skills", "one"), filepath.Join(l.Folder, "todos")} {
		folderAt(t, folder)
	}
	linkAt(t, filepath.Join(l.Main, "skills", "all"), elsewhere)
	linkAt(t, filepath.Join(l.Main, "skills", "gone"), gone)
	linkAt(t, filepath.Join(l.Main, "skills", "again"), filepath.Join(l.Main, "skills", "one"))
	linkAt(t, filepath.Join(l.Folder, "mine"), elsewhere)
	filetest.Remove(t, gone)
	filetest.Remove(t, filepath.Dir(gone))

	got, err := Ties(l, nil, OSFS{})

	// The drive of a folder that is not there can be back tomorrow.
	want := Connections{
		Elsewhere: []string{
			filepath.Join(l.Main, "skills", "all") + " leads to " + elsewhere,
			filepath.Join(l.Main, "skills", "gone") + " leads to " + gone,
		},
		Out: []string{filepath.Join(l.Folder, "mine") + " leads to " + elsewhere},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Ties = %+v, %v; want %+v", got, err, want)
	}
}

// A ".." after a link counts from the folder that the link leads to. Taken from the
// path as it is written, it can name another one.
func TestTies_FollowsALinkAsTheSystemDoes(t *testing.T) {
	f, l := fakeHome(t)
	f.folder(l.Folder)
	f.folder(filepath.Join(l.Folder, "todos"))
	f.folder(filepath.Join(l.Folder, "mine"))
	above := string(filepath.Separator) + ".." + string(filepath.Separator)
	hub, link := filepath.Join(l.Home, "hub"), filepath.Join(l.Main, "skills", "mine")
	f.link(hub, filepath.Join(l.Folder, "todos"))
	f.link(link, hub+above+"mine")
	// The name of the folder beside the main one begins with that one's.
	beside, from := l.Main+"-old", filepath.Join(l.Folder, "old")
	f.folder(beside)
	f.link(filepath.Join(l.Home, "main"), l.Main)
	f.link(from, filepath.Join(l.Home, "main")+above+filepath.Base(beside))

	got, err := Ties(l, nil, f)

	if want := []string{
		from + " leads to " + l.Main + ", and from there to " + beside,
		link + " leads to " + filepath.Join(l.Folder, "mine"),
	}; err != nil || !slices.Equal(got.Ties, want) {
		t.Errorf("Ties = %+v, %v; want %q", got, err, want)
	}
}

// Then the account's folder is itself in the main account's.
func TestTies_FindsTheMainAccountsFolderAtTheRootThatTheAccountIsBelow(t *testing.T) {
	f, l := fakeHome(t)
	f.folder(l.Folder)
	root := filepath.VolumeName(l.Home) + string(filepath.Separator)
	f.folder(root)
	f.link(l.Main, root)

	got, err := Ties(l, nil, f)

	want := Connections{Ties: []string{l.Folder + " leads to " + filepath.Join(l.Main, strings.TrimPrefix(l.Folder, root))}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Ties = %+v, %v; want %+v", got, err, want)
	}
}

// What is there can be lost, although nobody can look at it now.
func TestTies_NamesALinkOutOfTheFolderThatCannotBeFollowed(t *testing.T) {
	f, l := fakeHome(t)
	f.folder(l.Folder)
	link, locked := filepath.Join(l.Folder, "notes"), filepath.Join(l.Home, "locked")
	f.folder(locked)
	f.link(link, locked)
	f.change(link, func(e *fakeEntry) { e.followErr = fs.ErrPermission })

	got, err := Ties(l, nil, f)

	if want := (Connections{Out: []string{link + " leads to " + locked}}); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Ties = %+v, %v; want %+v", got, err, want)
	}
}

// A file that a cloud keeps is a reparse point as well, and leads nowhere else.
func TestTies_LeavesOutWhatACloudKeeps(t *testing.T) {
	f, l := fakeHome(t)
	f.folder(l.Folder)
	kept := filepath.Join(l.Main, "skills", "kept")
	f.file(kept, "a skill")
	f.change(kept, func(e *fakeEntry) { e.Link, e.Reparse = true, fsperm.CloudFile })
	if got, err := Ties(l, nil, f); err != nil || !reflect.DeepEqual(got, Connections{}) {
		t.Errorf("Ties = %+v, %v; want none", got, err)
	}
}

func TestTies_LeavesOutAFileElsewhere(t *testing.T) {
	f, l := fakeHome(t)
	f.folder(l.Folder)
	f.file(filepath.Join(l.Home, "dotfiles.md"), "Be brief.")
	f.link(filepath.Join(l.Main, memoryFile), filepath.Join(l.Home, "dotfiles.md"))
	f.link(filepath.Join(l.Folder, "mine.md"), filepath.Join(l.Home, "dotfiles.md"))
	f.link(filepath.Join(l.Folder, "gone.md"), filepath.Join(l.Folder, "none.md"))
	if got, err := Ties(l, nil, f); err != nil || !reflect.DeepEqual(got, Connections{}) {
		t.Errorf("Ties = %+v, %v; want none: a file holds no links, and a link to one goes alone", got, err)
	}
}

// Another account can have been set up on the links of this one.
func TestTies_WithOtherAccounts(t *testing.T) {
	l := sharingHome(t)
	other, alias, none := l.Main+"-c", l.Main+"-d", l.Main+"-e"
	folderAt(t, filepath.Join(other, "todos"))
	linkAt(t, filepath.Join(other, "projects"), filepath.Join(l.Folder, "projects"))
	linkAt(t, alias, l.Folder)
	linkAt(t, filepath.Join(l.Folder, "inside"), filepath.Join(l.Folder, "todos"))
	through := filepath.Join(other, "projects") + " leads to " + filepath.Join(l.Folder, "projects")

	before, err := Through(other, l.Folder, OSFS{})
	if want := []string{through + ", and from there to " + filepath.Join(l.Main, "projects")}; err != nil || !slices.Equal(before, want) {
		t.Errorf("Through = %q, %v; want %q", before, err, want)
	}
	mustApply(t, mustPlanRemoval(t, l).Steps)
	after, err := Ties(l, []string{other, alias, none}, OSFS{})
	if want := []string{through, alias + " leads to " + l.Folder}; err != nil || !slices.Equal(after.Ties, want) {
		t.Errorf("Ties = %+v, %v; want %q", after, err, want)
	}

	// What leads to the main account or to another one is searched there.
	elsewhere, from := filepath.Join(l.Home, "dotfiles"), filepath.Join(other, "skills")
	folderAt(t, elsewhere)
	linkAt(t, from, elsewhere)
	linkAt(t, filepath.Join(other, "agents"), filepath.Join(l.Main, "agents"))
	linkAt(t, filepath.Join(l.Main, "mine"), filepath.Join(other, "todos"))
	found, err := Ties(l, []string{other}, OSFS{})
	if want := []string{from + " leads to " + elsewhere}; err != nil || !slices.Equal(found.Elsewhere, want) {
		t.Errorf("Ties = %+v, %v; want %q elsewhere", found, err, want)
	}

	if ties, err := Through(other, none, OSFS{}); len(ties) > 0 || err != nil {
		t.Errorf("without the account's folder, Through = %q, %v; want none", ties, err)
	}
	refused := errors.New("refused")
	for _, change := range []func(f *fakeFS){
		func(f *fakeFS) { f.change(other, func(e *fakeEntry) { e.inspectErr = refused }) },
		func(f *fakeFS) { f.change(other, func(e *fakeEntry) { e.readErr = refused }) },
	} {
		f, l := fakeHome(t)
		f.folder(l.Folder)
		f.folder(other)
		change(f)
		if found, err := Ties(l, []string{other}, f); !errors.Is(err, refused) {
			t.Errorf("Ties = %+v, %v; want that it cannot tell", found, err)
		}
	}
}

// What cannot be looked at could lead anywhere.
func TestTies_SaysWhenItCannotTell(t *testing.T) {
	refused := errors.New("refused")
	for name, change := range map[string]func(f *fakeFS, l Layout){
		"a folder that cannot be listed": func(f *fakeFS, l Layout) {
			f.folder(filepath.Join(l.Folder, "todos"))
			f.change(filepath.Join(l.Folder, "todos"), func(e *fakeEntry) { e.readErr = refused })
		},
		"one in the main folder": func(f *fakeFS, l Layout) {
			f.change(filepath.Join(l.Main, "skills"), func(e *fakeEntry) { e.readErr = refused })
		},
		"a link that cannot be followed or read": func(f *fakeFS, l Layout) {
			f.link(filepath.Join(l.Folder, "odd"), filepath.Join(l.Home, "x"))
			f.change(filepath.Join(l.Folder, "odd"), func(e *fakeEntry) { e.followErr, e.targetErr = refused, refused })
		},
		"a file that cannot be looked at": func(f *fakeFS, l Layout) {
			f.folder(l.Folder, settingsName)
			f.file(filepath.Join(l.Folder, settingsName), "{}")
			f.change(filepath.Join(l.Folder, settingsName), func(e *fakeEntry) { e.inspectErr = refused })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.folder(l.Folder)
			change(f, l)
			if ties, err := Ties(l, nil, f); !errors.Is(err, refused) {
				t.Errorf("Ties = %q, %v; want that it cannot tell", ties, err)
			}
		})
	}
}

// What is known to connect the folders is said beside what cannot be searched.
func TestTies_GoesOnPastWhatItCannotSearch(t *testing.T) {
	f, l := fakeHome(t)
	refused, unread, denied := errors.New("refused"), errors.New("cannot be read"), errors.New("denied")
	in := func(name string) string { return filepath.Join(l.Folder, name) }
	a, c, d, e := l.Main+"-a", l.Main+"-c", l.Main+"-d", l.Main+"-e"
	big, gone := filepath.Join(l.Home, "big"), filepath.Join(l.Home, "gone")
	f.folder(filepath.VolumeName(l.Home) + string(filepath.Separator))
	f.folder(big)
	f.folder(l.Folder, "a.md", "locked", "todos", "z.md")
	f.folder(in("todos"))
	f.folder(in("locked"))
	f.change(in("locked"), func(e *fakeEntry) { e.readErr = unread })
	for _, name := range []string{"a.md", "z.md"} {
		f.file(in(name), "x")
	}
	f.change(in("a.md"), func(e *fakeEntry) { e.inspectErr = refused })
	shared := filepath.Join(l.Main, "z.md")
	f.file(shared, "x")
	f.change(l.Main, func(e *fakeEntry) { e.names = append(e.names, "z.md") })
	for _, path := range []string{shared, in("z.md")} {
		f.change(path, func(e *fakeEntry) { e.ID, e.Names = f.entries[shared].ID, 2 })
	}
	f.folder(a)
	f.change(a, func(e *fakeEntry) { e.inspectErr = denied })
	f.link(c, gone)
	for _, other := range []string{d, e} {
		f.folder(other)
		f.folder(filepath.Join(other, "locked"))
		f.change(filepath.Join(other, "locked"), func(e *fakeEntry) { e.readErr = unread })
		f.link(filepath.Join(other, "loop"), filepath.Join(other, "loop"))
		f.link(filepath.Join(other, "mine"), in("todos"))
	}
	f.link(in("notes"), big)
	f.link(filepath.Join(l.Main, "store"), big)

	got, err := Ties(l, []string{a, c, d, e}, f)

	want := Connections{
		Ties: []string{
			in("z.md") + " is the same file as " + shared,
			filepath.Join(d, "mine") + " leads to " + in("todos"),
			filepath.Join(e, "mine") + " leads to " + in("todos"),
		},
		Elsewhere: []string{filepath.Join(l.Main, "store") + " leads to " + big},
		Out:       []string{in("notes") + " leads to " + big},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Ties = %+v; want %+v", got, want)
	}
	reasons := []string{
		c + " cannot be searched, as " + gone + " is not there now", denied.Error(), unread.Error(), refused.Error(),
		filepath.Join(d, "loop") + " leads in a circle", filepath.Join(e, "loop") + " leads in a circle",
	}
	if err == nil || err.Error() != strings.Join(reasons, "\n") {
		t.Errorf("the error is %v; want each of %q once", err, reasons)
	}
	if missing := (*MissingError)(nil); !errors.As(err, &missing) || *missing != (MissingError{Folder: c, Missing: gone}) {
		t.Errorf("the error tells of %+v; want of %s", missing, c)
	}
}

func TestTies_WithoutTheMainFolder(t *testing.T) {
	l := sharingHome(t)
	mustApply(t, mustPlanRemoval(t, l).Steps)
	moveTo(t, l.Main, filepath.Join(l.Home, "kept"))
	if ties, err := Ties(l, nil, OSFS{}); err == nil || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Ties = %q, %v; want that the main folder is not there", ties, err)
	}
}

func TestHasLaunchers(t *testing.T) {
	f, l := fakeHome(t)
	if !HasLaunchers(l, f) {
		t.Error("HasLaunchers = false with every launcher there")
	}
	sh := Launchers(l)[len(Launchers(l))-1]
	f.file(sh.Path, string(sh.Content)+"# my notes\n")
	if !HasLaunchers(l, f) {
		t.Error("HasLaunchers = false with a comment of the user's in one, which starts claude all the same")
	}
	for i := range Launchers(l) {
		f, l := fakeHome(t)
		launcher := Launchers(l)[i]
		f.file(launcher.Path, "mine")
		if HasLaunchers(l, f) {
			t.Errorf("HasLaunchers = true with launcher %d of the user's own", i)
		}
		delete(f.entries, launcher.Path)
		if HasLaunchers(l, f) {
			t.Errorf("HasLaunchers = true without launcher %d", i)
		}
	}
	l.Bin = ""
	if HasLaunchers(l, f) {
		t.Error("HasLaunchers = true without a folder for them")
	}
}
