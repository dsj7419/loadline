package accountsetup

import (
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/skiptest"
)

func TestPlan_NewAccount(t *testing.T) {
	f, l := fakeHome(t)
	delete(f.entries, filepath.Join(l.Main, "plugins"))
	delete(f.entries, filepath.Join(l.Main, historyFile))
	for windows, newline := range map[bool]string{true: "\r\n", false: "\n"} {
		l.Windows = windows
		f.launchers(l)
		linked := func(name string) Step {
			return Step{Op: LinkDir, Path: filepath.Join(l.Folder, name), Target: filepath.Join(l.Main, name)}
		}

		setup := planFake(t, f, l)

		want := Setup{Steps: []Step{
			{Op: MakeDir, Path: l.Folder, Mode: 0o700},
			linked("skills"), linked("agents"), linked("commands"), linked("rules"),
			{Op: MakeDir, Path: filepath.Join(l.Main, "plugins"), Mode: 0o700},
			linked("plugins"), linked("projects"), linked("file-history"),
			{Op: WriteNew, Path: filepath.Join(l.Main, "history.jsonl"), Mode: 0o600},
			{Op: HardLink, Path: filepath.Join(l.Folder, "history.jsonl"), Target: filepath.Join(l.Main, "history.jsonl")},
			{Op: WriteNew, Path: filepath.Join(l.Folder, "CLAUDE.md"), Content: []byte("@~/.claude/CLAUDE.md" + newline), Mode: 0o600},
		}}
		if !reflect.DeepEqual(setup, want) {
			t.Errorf("on Windows: %v. Plan =\n%+v\nwant\n%+v", windows, setup, want)
		}
	}
}

func TestStep_String(t *testing.T) {
	top := t.TempDir()
	at := func(name string) string { return filepath.Join(top, name) }
	for _, tt := range []struct {
		step Step
		want string
	}{
		{Step{Op: MakeDir, Path: at(".claude-b")}, "created  " + at(".claude-b")},
		{Step{Op: LinkDir, Path: at("skills"), Target: at("main")}, "linked   skills"},
		{Step{Op: RemoveEmptyDir, Path: at("skills")}, "removed  skills (an empty folder)"},
		{Step{Op: HardLink, Path: at(historyFile), Target: at("main")}, "linked   history.jsonl"},
		{Step{Op: MoveAside, Path: at(historyFile), Target: at(firstBackup + "-*")}, "moved    history.jsonl to " + firstBackup + "-*"},
		{Step{Op: WriteNew, Path: at(historyFile)}, "created  " + at(historyFile)},
		{Step{Op: WriteNew, Path: at(memoryFile)}, "created  CLAUDE.md (imports ~/.claude/CLAUDE.md)"},
		{Step{Op: KeepDays, Path: at(settingsName), Content: []byte("365")}, "set      cleanupPeriodDays to 365 in settings.json"},
		{Step{Op: KeepDays, Path: at(settingsName), Content: []byte("365"), Was: "20"}, "set      cleanupPeriodDays to 365 in settings.json (was 20)"},
		{Step{Op: RemoveLink, Path: at("skills"), Target: at("main")}, "unlinked skills"},
		{Step{Op: RemoveName, Path: at(historyFile), Shared: at("main")}, "unlinked history.jsonl"},
		{Step{Op: RemoveFile, Path: at("claude-b")}, "removed  " + at("claude-b")},
		{Step{}, "unknown step 0"},
	} {
		if got := tt.step.String(); got != tt.want {
			t.Errorf("String of %+v = %q; want %q", tt.step, got, tt.want)
		}
	}
}

func TestPlan_InPlaceAccountHasNoSteps(t *testing.T) {
	l := newHome(t)
	setUp(t, l)
	useAccount(t, l)

	if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("Plan = %+v; want nothing", setup)
	}
}

// Links count by where they lead, not by how their targets are written.
func TestPlan_AcceptsALinkSpelledDifferently(t *testing.T) {
	for _, tt := range []struct {
		name string
		// make sets up the account in l, and returns the layout to plan with.
		make func(t *testing.T, l Layout) Layout
	}{
		{"a home directory that is a link, set up by its other name", func(t *testing.T, l Layout) Layout {
			t.Helper()
			alias := filepath.Join(filepath.Dir(l.Home), "alias")
			linkAt(t, alias, l.Home)
			setUp(t, layoutIn(alias))
			return l
		}},
		{"a home directory that is a link, looked at by its other name", func(t *testing.T, l Layout) Layout {
			t.Helper()
			alias := filepath.Join(filepath.Dir(l.Home), "alias")
			linkAt(t, alias, l.Home)
			setUp(t, l)
			return layoutIn(alias)
		}},
		{"a main folder that is a link", func(t *testing.T, l Layout) Layout {
			t.Helper()
			kept := filepath.Join(l.Home, "dotfiles", "claude")
			moveTo(t, l.Main, kept)
			linkAt(t, l.Main, kept)
			main := l
			main.Main = kept
			setUp(t, main)
			return l
		}},
		{"a link to a link", func(t *testing.T, l Layout) Layout {
			t.Helper()
			setUp(t, l)
			between := filepath.Join(l.Home, "between")
			linkAt(t, between, filepath.Join(l.Main, "skills"))
			filetest.Remove(t, filepath.Join(l.Folder, "skills"))
			linkAt(t, filepath.Join(l.Folder, "skills"), between)
			return l
		}},
		{"a link straight to where the user keeps the main account's", func(t *testing.T, l Layout) Layout {
			t.Helper()
			setUp(t, l)
			kept := filepath.Join(l.Home, "dotfiles", "skills")
			moveTo(t, filepath.Join(l.Main, "skills"), kept)
			linkAt(t, filepath.Join(l.Main, "skills"), kept)
			filetest.Remove(t, filepath.Join(l.Folder, "skills"))
			linkAt(t, filepath.Join(l.Folder, "skills"), kept)
			return l
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := tt.make(t, newHome(t))
			if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
				t.Errorf("Plan = %+v; want nothing", setup)
			}
		})
	}
}

// While the main account's folder lacks what a link leads to, the link leads
// nowhere, and only the path it holds tells that it is right.
func TestPlan_AcceptsALinkToAFolderThatIsStillToBeMade(t *testing.T) {
	l := newHome(t)
	setUp(t, l)
	alias := filepath.Join(filepath.Dir(l.Home), "alias")
	linkAt(t, alias, l.Home)
	missing := filepath.Join("plugins", "config.json")
	filetest.Remove(t, filepath.Join(l.Main, missing))
	filetest.Remove(t, filepath.Join(l.Main, "plugins"))

	for name, layout := range map[string]Layout{"the name it was linked by": l, "another name of the home directory": layoutIn(alias)} {
		want := Setup{Steps: []Step{{Op: MakeDir, Path: filepath.Join(layout.Main, "plugins"), Mode: 0o700}}}
		if setup := mustPlan(t, layout); !reflect.DeepEqual(setup, want) {
			t.Errorf("by %s, Plan = %+v; want %+v", name, setup, want)
		}
	}
}

// Two folders can have paths that differ in case alone, where a folder is set
// to tell case apart. What the links lead to decides then.
func TestPlan_DoesNotTrustASpellingOverWhereALinkLeads(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	main, account := filepath.Join(l.Main, "skills"), filepath.Join(l.Folder, "skills")
	f.change(account, func(e *fakeEntry) { e.target = filepath.Join(l.Main, "SKILLS") })
	f.folder(filepath.Join(l.Main, "SKILLS"), "other")

	want := []Conflict{{Path: account, Problem: "already exists and is not a link to " + main + ". Move it aside and re-run."}}
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{Conflicts: want}) {
		t.Errorf("Plan = %+v; want the conflicts %+v alone", setup, want)
	}

	delete(f.entries, main)
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{Conflicts: want}) {
		t.Errorf("while there is no %s, Plan = %+v; want the conflicts %+v alone", main, setup, want)
	}
}

func TestPlan_RepairsAnEmptyFolderWhereALinkBelongs(t *testing.T) {
	l := newHome(t)
	setUp(t, l)
	main, account := filepath.Join(l.Main, "agents"), filepath.Join(l.Folder, "agents")
	filetest.Remove(t, account)
	folderAt(t, account)

	setup := mustPlan(t, l)

	want := Setup{Steps: []Step{{Op: RemoveEmptyDir, Path: account}, {Op: LinkDir, Path: account, Target: main}}}
	if !reflect.DeepEqual(setup, want) {
		t.Errorf("Plan = %+v; want %+v", setup, want)
	}
	mustApply(t, setup.Steps)
	wantShared(t, l)
}

// Each of these is somebody's, so nothing at all is done, and the user is told
// of it in words that are true of it.
func TestPlan_RefusesWhatItDidNotMake(t *testing.T) {
	for _, tt := range []struct {
		name string
		// make puts something in the way in an account that is set up, and
		// returns its path and what is said of it, with REASON for a system's
		// own words.
		make func(t *testing.T, l Layout) (path, problem string)
	}{
		{"a folder with files", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			account := filepath.Join(l.Folder, "skills")
			filetest.Remove(t, account)
			fileAt(t, filepath.Join(account, "winch", "SKILL.md"), "mine")
			fileAt(t, filepath.Join(account, "anchor.md"), "mine")
			return account, "already exists and is not a link to " + filepath.Join(l.Main, "skills") +
				": it is a folder that holds anchor.md. Move it aside and re-run."
		}},
		{"a folder with nothing but the system's own file", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			account := filepath.Join(l.Folder, "agents")
			filetest.Remove(t, account)
			fileAt(t, filepath.Join(account, ".DS_Store"), "mine")
			return account, "already exists and is not a link to " + filepath.Join(l.Main, "agents") +
				": it is a folder that holds .DS_Store. Move it aside and re-run."
		}},
		{"a file", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			account := filepath.Join(l.Folder, "commands")
			filetest.Remove(t, account)
			fileAt(t, account, "mine")
			return account, "already exists and is not a link to " + filepath.Join(l.Main, "commands") + ". Move it aside and re-run."
		}},
		{"a link elsewhere", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			account, other := filepath.Join(l.Folder, "plugins"), filepath.Join(l.Home, "other")
			filetest.Remove(t, account)
			folderAt(t, other)
			linkAt(t, account, other)
			return account, "already exists and is not a link to " + filepath.Join(l.Main, "plugins") + ". Move it aside and re-run."
		}},
		{"a link that leads nowhere", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			account, other := filepath.Join(l.Folder, "projects"), filepath.Join(l.Home, "other")
			filetest.Remove(t, account)
			folderAt(t, other)
			linkAt(t, account, other)
			filetest.Remove(t, other)
			return account, "cannot be followed to " + filepath.Join(l.Main, "projects") + " (REASON). Move it aside and re-run."
		}},
		{"a link to something else that the main folder lacks, as it does the right one", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			account := filepath.Join(l.Folder, "projects")
			moveTo(t, filepath.Join(l.Main, "projects"), filepath.Join(l.Home, "projects"))
			filetest.Remove(t, account)
			deadLinkAt(t, account, filepath.Join(l.Main, "gone"))
			return account, "cannot be followed to " + filepath.Join(l.Main, "projects") + " (REASON). Move it aside and re-run."
		}},
		{"a link of the user's in the main folder that leads nowhere", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			main, other := filepath.Join(l.Main, "skills"), filepath.Join(l.Home, "other")
			moveTo(t, main, filepath.Join(l.Home, "skills"))
			folderAt(t, other)
			linkAt(t, main, other)
			filetest.Remove(t, other)
			return main, "is a link to " + other + ", which cannot be found. Bring that back or remove the link, and re-run."
		}},
		{"a file in the main folder", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			main := filepath.Join(l.Main, "agents")
			moveTo(t, main, filepath.Join(l.Home, "agents"))
			fileAt(t, main, "mine")
			return main, "is not a folder. Move it aside and re-run."
		}},
		{"an account's folder that is a link", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			kept := filepath.Join(l.Home, "kept")
			moveTo(t, l.Folder, kept)
			linkAt(t, l.Folder, kept)
			return l.Folder, "is not an ordinary folder, and the account needs one of its own there. Move it aside and re-run."
		}},
		{"an account's folder that is a link to the main one", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
			linkAt(t, l.Folder, l.Main)
			return l.Folder, "leads to " + l.Main + ", the main account's folder, and the account needs one of its own there. " +
				"Move it aside and re-run."
		}},
		{"an account's folder that is a link to where the main one is kept", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			kept := filepath.Join(l.Home, "dotfiles", "claude")
			moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
			moveTo(t, l.Main, kept)
			linkAt(t, l.Main, kept)
			linkAt(t, l.Folder, kept)
			return l.Folder, "leads to " + l.Main + ", the main account's folder, and the account needs one of its own there. " +
				"Move it aside and re-run."
		}},
		{"an account's folder that is a file", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
			fileAt(t, l.Folder, "mine")
			return l.Folder, "is not an ordinary folder, and the account needs one of its own there. Move it aside and re-run."
		}},
		{"an account's folder that the main one leads to", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			moveTo(t, l.Folder, filepath.Join(l.Home, "kept"))
			moveTo(t, l.Main, l.Folder)
			linkAt(t, l.Main, l.Folder)
			return l.Folder, "is the folder that " + l.Main + " leads to, so it is the main account's own. Choose another name."
		}},
		{"a main folder that is a file", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			moveTo(t, l.Main, filepath.Join(l.Home, "kept"))
			fileAt(t, l.Main, "mine")
			return l.Main, "is not a folder. Move it aside and re-run."
		}},
		{"a main folder that is a link that leads nowhere", func(t *testing.T, l Layout) (string, string) {
			t.Helper()
			moveTo(t, l.Main, filepath.Join(l.Home, "kept"))
			linkAt(t, l.Main, filepath.Join(l.Home, "kept"))
			moveTo(t, filepath.Join(l.Home, "kept"), filepath.Join(l.Home, "elsewhere"))
			return l.Main, "is a link to " + filepath.Join(l.Home, "kept") + ", which cannot be found. Bring that back or remove the link, and re-run."
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			l := newHome(t)
			setUp(t, l)
			// Something is left to do, which must not be done.
			filetest.Remove(t, filepath.Join(l.Folder, memoryFile))
			path, problem := tt.make(t, l)
			before := filetest.Tree(t, l.Home)

			setup := mustPlan(t, l)

			want := regexp.MustCompile("^" + strings.Replace(regexp.QuoteMeta(problem), "REASON", ".+", 1) + "$")
			if len(setup.Conflicts) != 1 || setup.Conflicts[0].Path != path || !want.MatchString(setup.Conflicts[0].Problem) {
				t.Errorf("Conflicts = %+v; want one of %s that %s", setup.Conflicts, path, problem)
			}
			if setup.Steps != nil {
				t.Errorf("Steps = %v; want none", lines(setup.Steps))
			}
			filetest.WantTree(t, l.Home, before)
		})
	}
}

func TestPlan_ReportsEveryConflict(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	f.file(filepath.Join(l.Folder, "skills"), "mine")
	f.folder(filepath.Join(l.Folder, "projects"), "mine")
	f.file(filepath.Join(l.Main, "agents"), "mine")

	setup := planFake(t, f, l)

	var paths []string
	for _, conflict := range setup.Conflicts {
		paths = append(paths, conflict.Path)
	}
	want := []string{filepath.Join(l.Folder, "skills"), filepath.Join(l.Main, "agents"), filepath.Join(l.Folder, "projects")}
	if !slices.Equal(paths, want) {
		t.Errorf("conflicts at %v; want %v", paths, want)
	}
	if got, want := setup.Conflicts[1].String(), want[1]+" is not a folder. Move it aside and re-run."; got != want {
		t.Errorf("String = %q; want %q", got, want)
	}
}

// Every text about something in the way, whole. Whoever follows one to the
// letter must lose nothing: only a link that leads nowhere is ever called
// something to remove, and what the system will not open is the user's.
func TestPlan_SaysWhatIsInTheWayAndWhatToDo(t *testing.T) {
	refuse := func(err error) func(*fakeEntry) { return func(e *fakeEntry) { e.followErr = err } }
	for _, tt := range []struct {
		name string
		// put changes a home in which the account is set up. other is a path
		// that is free.
		put func(f *fakeFS, l Layout, other string)
		// at is the path of the conflict, and want what is said of it. HOME
		// stands for the home directory.
		at, want string
	}{
		{
			"the main account's folder is a link that leads nowhere",
			func(f *fakeFS, l Layout, other string) { f.link(l.Main, other) },
			".claude", "is a link to HOME/other, which cannot be found. Bring that back or remove the link, and re-run.",
		},
		{
			"the main account's folder is one that the user may not open",
			func(f *fakeFS, l Layout, _ string) { f.change(l.Main, refuse(fs.ErrPermission)) },
			".claude", "cannot be opened by Loadline (permission denied). Nothing was changed.",
		},
		{
			"the main account's folder is on a volume without a drive letter",
			func(f *fakeFS, l Layout, _ string) { f.change(l.Main, refuse(fspath.ErrNoDriveLetter)) },
			".claude", "cannot be opened by Loadline (the volume has no drive letter). Nothing was changed.",
		},
		{
			"the main account's folder is a file",
			func(f *fakeFS, l Layout, _ string) { f.file(l.Main, "mine") },
			".claude", "is not a folder. Move it aside and re-run.",
		},
		{
			"a folder of the main account's is a link that leads nowhere",
			func(f *fakeFS, l Layout, other string) { f.link(filepath.Join(l.Main, "projects"), other) },
			".claude/projects", "is a link to HOME/other, which cannot be found. Bring that back or remove the link, and re-run.",
		},
		{
			"a folder of the main account's is one that the user may not open",
			func(f *fakeFS, l Layout, _ string) {
				f.change(filepath.Join(l.Main, "projects"), refuse(fs.ErrPermission))
			},
			".claude/projects", "cannot be opened by Loadline (permission denied). Nothing was changed.",
		},
		{
			"a folder of the main account's is a link to one that the user may not open",
			func(f *fakeFS, l Layout, other string) {
				f.folder(other)
				f.change(other, refuse(fs.ErrPermission))
				f.link(filepath.Join(l.Main, "projects"), other)
			},
			".claude/projects", "cannot be opened by Loadline (permission denied). Nothing was changed.",
		},
		{
			"a folder of the main account's is in a cloud's keep, and the cloud has lost it",
			func(f *fakeFS, l Layout, _ string) {
				f.change(filepath.Join(l.Main, "projects"), func(e *fakeEntry) {
					e.Link, e.Reparse, e.followErr = true, fspath.CloudFile, fs.ErrNotExist
				})
			},
			".claude/projects", "cannot be opened by Loadline (file does not exist). Nothing was changed.",
		},
		{
			"a folder of the main account's is a file",
			func(f *fakeFS, l Layout, _ string) { f.file(filepath.Join(l.Main, "projects"), "mine") },
			".claude/projects", "is not a folder. Move it aside and re-run.",
		},
		{
			"the account's folder leads to the main one",
			func(f *fakeFS, l Layout, _ string) { f.link(l.Folder, l.Main) },
			".claude-b", "leads to HOME/.claude, the main account's folder, and the account needs one of its own there. Move it aside and re-run.",
		},
		{
			"the account's folder leads to another one, with a file in the way in it",
			func(f *fakeFS, l Layout, other string) {
				f.folder(other, "agents")
				f.link(l.Folder, other)
				f.file(filepath.Join(l.Folder, "agents"), "mine")
			},
			".claude-b", "is not an ordinary folder, and the account needs one of its own there. Move it aside and re-run.",
		},
		{
			"the account's folder is the one that the main one leads to",
			func(f *fakeFS, l Layout, _ string) { f.link(l.Main, l.Folder) },
			".claude-b", "is the folder that HOME/.claude leads to, so it is the main account's own. Choose another name.",
		},
		{
			"a file where a link belongs",
			func(f *fakeFS, l Layout, _ string) { f.file(filepath.Join(l.Folder, "agents"), "mine") },
			".claude-b/agents", "already exists and is not a link to HOME/.claude/agents. Move it aside and re-run.",
		},
		{
			"a folder with files where a link belongs",
			func(f *fakeFS, l Layout, _ string) { f.folder(filepath.Join(l.Folder, "agents"), "pilot.md") },
			".claude-b/agents", "already exists and is not a link to HOME/.claude/agents: it is a folder that holds pilot.md. Move it aside and re-run.",
		},
		{
			"a link elsewhere",
			func(f *fakeFS, l Layout, other string) {
				f.folder(other)
				f.link(filepath.Join(l.Folder, "agents"), other)
			},
			".claude-b/agents", "already exists and is not a link to HOME/.claude/agents. Move it aside and re-run.",
		},
		{
			"a link that cannot be followed",
			func(f *fakeFS, l Layout, other string) {
				f.folder(other)
				f.link(filepath.Join(l.Folder, "agents"), other)
				f.change(filepath.Join(l.Folder, "agents"), refuse(fspath.ErrNoDriveLetter))
			},
			".claude-b/agents", "cannot be followed to HOME/.claude/agents (the volume has no drive letter). Move it aside and re-run.",
		},
		{
			"a link that leads nowhere, to the right name in another folder",
			func(f *fakeFS, l Layout, other string) {
				delete(f.entries, filepath.Join(l.Main, "agents"))
				f.folder(other)
				f.link(filepath.Join(l.Folder, "agents"), filepath.Join(other, "agents"))
			},
			".claude-b/agents", "cannot be followed to HOME/.claude/agents (read HOME/other/agents: file does not exist). Move it aside and re-run.",
		},
		{
			"a file where a link belongs, to a folder of the main account's that is a file too",
			func(f *fakeFS, l Layout, _ string) {
				f.file(filepath.Join(l.Main, "agents"), "mine")
				f.file(filepath.Join(l.Folder, "agents"), "mine")
			},
			".claude/agents", "is not a folder. Move it aside and re-run.",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.share(l)
			tt.put(f, l, filepath.Join(l.Home, "other"))

			setup := planFake(t, f, l)

			inHome := regexp.MustCompile(`HOME[\w/.-]*[\w-]`)
			want := Conflict{
				Path:    filepath.Join(l.Home, filepath.FromSlash(tt.at)),
				Problem: inHome.ReplaceAllStringFunc(tt.want, func(path string) string { return filepath.Join(l.Home, filepath.FromSlash(path[len("HOME"):])) }),
			}
			if !reflect.DeepEqual(setup, Setup{Conflicts: []Conflict{want}}) {
				t.Errorf("Plan = %+v\nwant the one conflict\n%s", setup, want)
			}
		})
	}
}

// The order in which a system lists a folder says nothing.
func TestPlan_NamesTheSameFileWhateverTheOrder(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	account := filepath.Join(l.Folder, "skills")
	for _, names := range [][]string{{"winch", "anchor", "moor"}, {"moor", "winch", "anchor"}, {"anchor", "moor", "winch"}} {
		f.folder(account, names...)
		setup := planFake(t, f, l)
		if len(setup.Conflicts) != 1 || !strings.Contains(setup.Conflicts[0].Problem, "it is a folder that holds anchor.") {
			t.Errorf("listed as %v, the conflicts are %+v; want one that names anchor", names, setup.Conflicts)
		}
	}
}

// Where the main account's folder holds a link of the user's own, that link is
// linked to by its name, so that it can lead elsewhere later.
func TestPlan_LinksToTheUsersOwnLinkByItsName(t *testing.T) {
	l := newHome(t)
	kept := filepath.Join(l.Home, "dotfiles", "skills")
	moveTo(t, filepath.Join(l.Main, "skills"), kept)
	linkAt(t, filepath.Join(l.Main, "skills"), kept)

	mustApply(t, mustPlanSteps(t, l))

	wantShared(t, l)
	fileAt(t, filepath.Join(l.Folder, "skills", "written.md"), "a skill")
	if got := filetest.Tree(t, kept)["written.md"]; got != filetest.FileOf("a skill") {
		t.Errorf("written through both links, the user's folder holds %q; want the file", got)
	}
}

// The main account's folder can link into the other account's, set up by hand
// the other way round. The folder there is what both share, so an empty one is
// not in the way.
func TestPlan_LeavesAFolderThatTheMainAccountLinksTo(t *testing.T) {
	l := newHome(t)
	setUp(t, l)
	main, account := filepath.Join(l.Main, "agents"), filepath.Join(l.Folder, "agents")
	filetest.Remove(t, account)
	moveTo(t, main, filepath.Join(l.Home, "agents"))
	folderAt(t, account)
	linkAt(t, main, account)

	if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("Plan = %+v; want nothing", setup)
	}
}

func TestPlan_RelinksAnUnlinkedHistory(t *testing.T) {
	for _, mainHasOne := range []bool{true, false} {
		f, l := fakeHome(t)
		f.share(l)
		main, account := filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, historyFile)
		backup := filepath.Join(l.Folder, firstBackup+"-*")
		// Another file that holds the same is not the same file.
		f.file(account, "a prompt")
		steps := []Step{
			{Op: MoveAside, Path: account, Target: backup, Shared: main},
			{Op: HardLink, Path: account, Target: main},
		}
		if !mainHasOne {
			delete(f.entries, main)
			steps = append([]Step{{Op: WriteNew, Path: main, Mode: 0o600}}, steps...)
		}

		setup := planFake(t, f, l)

		want := Setup{Steps: steps, Warnings: []string{account + " is a file of its own and not " + main + ", so prompts typed on this " +
			"account can be missing from the shared history. Once the two are linked, look for them in " + backup +
			": Loadline keeps that file and merges nothing."}}
		if !reflect.DeepEqual(setup, want) {
			t.Errorf("with a main history: %v. Plan =\n%+v\nwant\n%+v", mainHasOne, setup, want)
		}
	}
}

// A history that is no ordinary file cannot have a second name. That is the
// user's doing, and keeps nothing else from being shared.
func TestPlan_LeavesAHistoryThatIsNoOrdinaryFile(t *testing.T) {
	asLink := func(f *fakeFS, path, home string) {
		f.file(filepath.Join(home, "kept.jsonl"), "a prompt")
		f.link(path, filepath.Join(home, "kept.jsonl"))
	}
	for name, put := range map[string]func(f *fakeFS, path, home string){
		"a link":                    asLink,
		"a link that leads nowhere": func(f *fakeFS, path, home string) { f.link(path, filepath.Join(home, "gone")) },
		"a folder":                  func(f *fakeFS, path, _ string) { f.folder(path) },
		"a file in a cloud's keep": func(f *fakeFS, path, _ string) {
			f.file(path, "")
			f.change(path, func(e *fakeEntry) { e.Link, e.Reparse = true, fspath.CloudFile })
		},
	} {
		for _, inMain := range []bool{true, false} {
			f, l := fakeHome(t)
			f.share(l)
			path, advice := filepath.Join(l.Folder, historyFile), "Move it aside and re-run."
			if inMain {
				path, advice = filepath.Join(l.Main, historyFile), "Loadline leaves it as it is."
			}
			put(f, path, l.Home)
			delete(f.entries, filepath.Join(l.Folder, memoryFile))

			setup := planFake(t, f, l)

			warning := "history.jsonl is not shared: " + path + " is not an ordinary file, and only one can have a name in both folders. " + advice
			if !slices.Equal(setup.Warnings, []string{warning}) || setup.Conflicts != nil {
				t.Errorf("%s at %s: warnings %q, conflicts %v; want the warning %q alone", name, path, setup.Warnings, setup.Conflicts, warning)
			}
			if got := lines(setup.Steps); !slices.Equal(got, []string{"created  CLAUDE.md (imports ~/.claude/CLAUDE.md)"}) {
				t.Errorf("%s at %s: steps %q; want CLAUDE.md alone", name, path, got)
			}
		}
	}
}

// A history can be shared by a link that the user made.
func TestPlan_AcceptsAHistorySharedByALink(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	main, account := filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, historyFile)
	f.link(account, main)
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("a link to the main account's: Plan = %+v; want nothing", setup)
	}

	f.file(account, "a prompt")
	f.link(main, account)
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("the main account's a link to it: Plan = %+v; want nothing", setup)
	}
}

// Nothing was typed on the main account so far, and the user's link already
// leads to where its history will be. That is made then, and the link stays.
func TestPlan_AcceptsALinkToAHistoryThatIsStillToBeMade(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	main, account := filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, historyFile)
	delete(f.entries, main)
	f.link(account, main)

	want := Setup{Steps: []Step{{Op: WriteNew, Path: main, Mode: 0o600}}}
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
		t.Errorf("Plan = %+v; want %+v", setup, want)
	}
}

func TestPlan_NamesTheMainHistoryWhereNeitherIsAnOrdinaryFile(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	main := filepath.Join(l.Main, historyFile)
	f.folder(main)
	f.folder(filepath.Join(l.Folder, historyFile))

	setup := planFake(t, f, l)

	if len(setup.Warnings) != 1 || !strings.Contains(setup.Warnings[0], main+" is not an ordinary file") {
		t.Errorf("Warnings = %q; want one, about %s", setup.Warnings, main)
	}
}

// While the main account's history leads nowhere, nothing is shared by it, though
// the account's leads to the same.
func TestPlan_LeavesAMainHistoryThatLeadsNowhere(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	main, account := filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, historyFile)
	delete(f.entries, main)
	f.link(main, filepath.Join(l.Home, "gone.jsonl"))
	f.link(account, main)

	want := Setup{Warnings: []string{"history.jsonl is not shared: " + main + " is not an ordinary file, " +
		"and only one can have a name in both folders. Loadline leaves it as it is."}}
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
		t.Errorf("Plan = %+v; want %+v", setup, want)
	}
	if got := Classify(l.Home, l.Folder, f); got != SharingIncomplete {
		t.Errorf("Classify = %d; want SharingIncomplete, %d", got, SharingIncomplete)
	}
}

// A link of the account's to another history that is missing too is not one to
// the main account's.
func TestPlan_LeavesALinkToAnotherMissingHistory(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	account := filepath.Join(l.Folder, historyFile)
	delete(f.entries, filepath.Join(l.Main, historyFile))
	f.link(account, filepath.Join(l.Home, "gone", historyFile))

	want := Setup{Warnings: []string{"history.jsonl is not shared: " + account + " is not an ordinary file, " +
		"and only one can have a name in both folders. Move it aside and re-run."}}
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
		t.Errorf("Plan = %+v; want %+v", setup, want)
	}
	if got := Classify(l.Home, l.Folder, f); got != SharingIncomplete {
		t.Errorf("Classify = %d; want SharingIncomplete, %d", got, SharingIncomplete)
	}
}

// Where the two histories cannot be compared, neither is moved.
func TestPlan_StopsWhereTheHistoriesCannotBeCompared(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	refused := errors.New("refused")
	f.file(filepath.Join(l.Folder, historyFile), "a prompt")
	f.change(filepath.Join(l.Folder, historyFile), func(e *fakeEntry) { e.sameErr = refused })

	if setup, err := Plan(l, f, testNow); !errors.Is(err, refused) || !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("Plan = %+v, %v; want the error alone", setup, err)
	}
}

func TestPlan_WarnsBesideAConflict(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	f.file(filepath.Join(l.Folder, "agents"), "mine")
	f.file(filepath.Join(l.Folder, historyFile), "a prompt")
	f.file(filepath.Join(l.Folder, memoryFile), "Be brief.")

	setup := planFake(t, f, l)

	if len(setup.Conflicts) != 1 || len(setup.Warnings) != 2 || setup.Steps != nil {
		t.Errorf("Plan = %+v; want one conflict, two warnings and no step", setup)
	}
}

// An import counts only where it clearly stands in the text. Everywhere else
// the user is told that instructions may be missing.
func TestPlan_WarnsOfAClaudeMdWithoutAnImportThatIsRead(t *testing.T) {
	const line = "@~/.claude/CLAUDE.md\n"
	for name, content := range map[string]string{
		"nothing":                                            "",
		"something else":                                     "Be brief.\n",
		"an import of another file":                          "@~/.claude/CLAUDE.md.bak\n",
		"no white space before it":                           "x" + line,
		"half of it":                                         "@~/.claude/claude\n",
		"another letter case":                                "@~/.claude/claude.md\n",
		"in a code span":                                     "Read `@~/.claude/CLAUDE.md`.\n",
		"in a code span with blanks":                         "Read ` @~/.claude/CLAUDE.md `.\n",
		"in a code span with two backticks":                  "Read `` @~/.claude/CLAUDE.md ``.\n",
		"in a code span over three lines":                    "Read `this:\n" + line + "and` that.\n",
		"in a code span after an escaped one":                "\\`a` b\n" + line + "`c`\n",
		"in a code block":                                    "```\n" + line + "```\n",
		"in a code block of a language":                      "``` md\n" + line + "```\n",
		"in a code block with tildes":                        "~~~\n" + line + "~~~\n",
		"in a code block that is indented":                   "Like this:\n\n   ```\n   " + line + "   ```\n",
		"in a code block that does not end":                  "```\n\n" + line,
		"in a code block after a shorter fence":              "````\n```\n" + line + "````\n",
		"in a code block after the other fence":              "~~~\n```\n" + line + "~~~\n",
		"in a code block after a fence with text":            "```\n``` md\n" + line + "```\n",
		"in a code block after an indented fence":            "```\n    ```\n" + line + "```\n",
		"in a code block in a list":                          "- ```\n  " + line + "  ```\n",
		"in a code block in a quote":                         "> ~~~\n> " + line + "> ~~~\n",
		"in an indented code block":                          "Like this:\n\n    " + line,
		"in an indented code block in a list":                "-     " + line,
		"in an indented code block in a quote":               ">     " + line,
		"in a code block after a tag in the paragraph":       "<important>\n```\n\n```\n\n" + line + "```\n",
		"in a code block after what only looks like a fence": "``` a`b\n```\n" + line + "```\n",
		"in a code span after one over two lines":            "a `b\nc `d` e\n" + line + "f` g\n",
		"in a code span with two backticks over three lines": "``\n" + line + "``\n",
		"in a comment over an empty line":                    "<!--\n\n" + line + "-->\n",
		"in a code block after one that a list ended":        "- Run\n  ```\n  make\n```\n" + line + "```\n",
		"in a code block after one that a line ended":        "- Run\n  ```\n  make\nit.\n  ```\n" + line + "  ```\n",
		"in a code block after a deeper fence in a list":     "- Run\n  ```\n  make\n    ```\n  ```\n  " + line + "  ```\n",
		"after a tag in the paragraph":                       "<important>\n" + line,
		"on a line with a tag":                               "<b>Follow</b> @~/.claude/CLAUDE.md too.\n",
		"in a tag's text over a blank line":                  "<pre>\n\n" + line + "</pre>\n",
		"in a footnote":                                      "[^1]: @~/.claude/CLAUDE.md\n",
		"in the definition of a link":                        "[main]:\n" + line,
		"in a link":                                          "See [the rules]( @~/.claude/CLAUDE.md ).\n",
		"in the title of a link":                             "[the rules](x.md \"see @~/.claude/CLAUDE.md too\")\n",
		"in a link over two lines":                           "See [the\nrules](\n" + line + ").\n",
		"after a tab":                                        "\t" + line,
		"in a comment":                                       "<!-- " + strings.TrimSpace(line) + " -->\n",
		"in a comment over three lines":                      "<!--\n" + line + "-->\n",
	} {
		t.Run(name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.share(l)
			path := filepath.Join(l.Folder, memoryFile)
			f.file(path, content)

			want := Setup{Warnings: []string{path + " does not clearly import the main account's, so this account may miss the instructions there. " +
				"Loadline leaves the file as it is. To share them, put the line @~/.claude/CLAUDE.md at its top."}}
			if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
				t.Errorf("Plan = %+v; want %+v", setup, want)
			}
			if got := Classify(l.Home, l.Folder, f); got != SharingIncomplete {
				t.Errorf("Classify = %d; want SharingIncomplete, %d", got, SharingIncomplete)
			}
			// What the warning tells the user to do helps.
			f.file(path, line+content)
			if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{}) {
				t.Errorf("with the line at the top, Plan = %+v; want nothing", setup)
			}
		})
	}
}

func TestPlan_AcceptsAClaudeMdThatImportsTheMainAccounts(t *testing.T) {
	const line = "@~/.claude/CLAUDE.md\n"
	for name, content := range map[string]string{
		"alone, as on Windows":                "@~/.claude/CLAUDE.md\r\n",
		"alone":                               line,
		"without a line's end":                "@~/.claude/CLAUDE.md",
		"after a byte order mark":             "\ufeff@~/.claude/CLAUDE.md\r\n",
		"after a heading":                     "# This account\r\n\r\n@~/.claude/CLAUDE.md\r\n\r\nBe brief.\r\n",
		"lines that end as on old Macs":       "Be brief.\r@~/.claude/CLAUDE.md\r",
		"in a list":                           "- Follow @~/.claude/CLAUDE.md too.\n",
		"in a quote":                          "> " + line,
		"indented a little":                   "   " + line,
		"after a code block":                  "```sh\nmake test\n```\n" + line,
		"after a code block, as on Windows":   "```sh\r\nmake test\r\n```\r\n@~/.claude/CLAUDE.md\r\n",
		"after a code block in a list":        "- Run\n  ```sh\n  make test\n\n  ```\n\n" + line,
		"after one with a longer end":         "~~~\nmake test\n~~~~~ \n" + line,
		"after a line with code":              "Run `make` and `make test`.\n" + line,
		"after a paragraph with one backtick": "The ` key.\n\n" + line,
		"after two tildes":                    "~~\n\n" + line,
		"after a paragraph with a tag":        "<important>\nBe brief.\n</important>\n\n" + line,
		"after a paragraph with a link":       "See [the rules](x.md).\n\n" + line,
		"before code":                         line + "```\nmake test\n",
		"in the largest file that is read":    line + strings.Repeat("a", 4<<20-len(line)),
	} {
		t.Run(name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.share(l)
			f.file(filepath.Join(l.Folder, memoryFile), content)
			if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{}) {
				t.Errorf("Plan = %+v; want nothing", setup)
			}
		})
	}
}

// In these files the line at the top would not help, so the warning says why.
func TestPlan_SaysWhyAnImportIsNotSeen(t *testing.T) {
	const line = "@~/.claude/CLAUDE.md\n"
	utf16 := func(mark, before, after string) string {
		text := mark
		for _, letter := range line {
			text += before + string(letter) + after
		}
		return text
	}
	for name, tt := range map[string]struct{ content, why string }{
		"a file that is skipped for its size": {line + strings.Repeat("a", 4<<20+1-len(line)), "it is over 4 MiB, and Claude Code skips such a file"},
		"UTF-16, as PowerShell 5 writes it":   {utf16("\xff\xfe", "", "\x00"), "it is in UTF-16; save it as UTF-8"},
		"UTF-16 in the other order":           {utf16("\xfe\xff", "\x00", ""), "it is in UTF-16; save it as UTF-8"},
	} {
		t.Run(name, func(t *testing.T) {
			f, l := fakeHome(t)
			f.share(l)
			path := filepath.Join(l.Folder, memoryFile)
			f.file(path, tt.content)

			want := Setup{Warnings: []string{"Loadline does not see that this account follows the main account's CLAUDE.md, and leaves " +
				path + " as it is: " + tt.why}}
			if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
				t.Errorf("Plan = %+v; want %+v", setup, want)
			}
			if got := Classify(l.Home, l.Folder, f); got != SharingIncomplete {
				t.Errorf("Classify = %d; want SharingIncomplete, %d", got, SharingIncomplete)
			}
		})
	}
}

func TestPlan_AcceptsAClaudeMdThatIsTheMainAccounts(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	f.link(filepath.Join(l.Folder, memoryFile), filepath.Join(l.Main, memoryFile))

	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("Plan = %+v; want nothing", setup)
	}
}

func TestPlan_WarnsOfAClaudeMdThatLinksElsewhere(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	path, other := filepath.Join(l.Folder, memoryFile), filepath.Join(l.Home, "notes.md")
	f.file(other, "Be brief.")
	f.link(path, other)

	if setup := planFake(t, f, l); len(setup.Warnings) != 1 || !strings.HasPrefix(setup.Warnings[0], path+" does not clearly import") {
		t.Errorf("Plan = %+v; want one warning, about %s", setup, path)
	}
}

// What a file that cannot be read holds is not known, and not said.
func TestPlan_WarnsOfAClaudeMdItCannotRead(t *testing.T) {
	f, l := fakeHome(t)
	f.share(l)
	f.change(filepath.Join(l.Folder, memoryFile), func(e *fakeEntry) { e.readErr = fs.ErrPermission })

	want := Setup{Warnings: []string{"Loadline does not see that this account follows the main account's CLAUDE.md, and leaves " +
		filepath.Join(l.Folder, memoryFile) + " as it is: permission denied"}}
	if setup := planFake(t, f, l); !reflect.DeepEqual(setup, want) {
		t.Errorf("Plan = %+v; want %+v", setup, want)
	}
}

func TestPlan_RefusesWithoutTheMainAccount(t *testing.T) {
	l := layoutIn(t.TempDir())
	folderAt(t, l.Folder)

	setup, err := Plan(l, OSFS{}, testNow)

	if err == nil || err.Error() != "~/.claude does not exist; run claude once, then add accounts" {
		t.Errorf("Plan = %v; want that ~/.claude does not exist", err)
	}
	if !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("Plan = %+v; want nothing beside the error", setup)
	}
}

// A path that Plan cannot look at is no missing one, and nothing is planned
// around it.
func TestPlan_StopsAtWhatItCannotLookAt(t *testing.T) {
	refused := errors.New("refused")
	for _, at := range []func(l Layout) string{
		func(l Layout) string { return l.Main },
		func(l Layout) string { return l.Folder },
		func(l Layout) string { return filepath.Join(l.Main, "projects") },
		func(l Layout) string { return filepath.Join(l.Folder, "projects") },
		func(l Layout) string { return filepath.Join(l.Main, historyFile) },
		func(l Layout) string { return filepath.Join(l.Folder, historyFile) },
		func(l Layout) string { return filepath.Join(l.Folder, memoryFile) },
	} {
		f, l := fakeHome(t)
		f.share(l)
		f.change(at(l), func(e *fakeEntry) { e.inspectErr = refused })

		if setup, err := Plan(l, f, testNow); !errors.Is(err, refused) || !reflect.DeepEqual(setup, Setup{}) {
			t.Errorf("%s cannot be looked at: Plan = %+v, %v; want the error alone", at(l), setup, err)
		}
	}

	f, l := fakeHome(t)
	f.share(l)
	f.folder(filepath.Join(l.Folder, "skills"))
	f.change(filepath.Join(l.Folder, "skills"), func(e *fakeEntry) { e.readErr = refused })
	if setup, err := Plan(l, f, testNow); !errors.Is(err, refused) || !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("a folder that cannot be listed: Plan = %+v, %v; want the error alone", setup, err)
	}
}

func TestPlan_ChangesNothing(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, l Layout){
		"a new account": func(*testing.T, Layout) {},
		"an account with something to repair everywhere": func(t *testing.T, l Layout) {
			t.Helper()
			useAccount(t, l)
			folderAt(t, filepath.Join(l.Folder, "skills"))
			fileAt(t, filepath.Join(l.Folder, historyFile), "mine")
			fileAt(t, filepath.Join(l.Folder, memoryFile), "mine")
			filetest.Remove(t, filepath.Join(l.Main, "agents", "pilot.md"))
			filetest.Remove(t, filepath.Join(l.Main, "agents"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			l := newHome(t)
			make(t, l)
			before := filetest.Tree(t, l.Home)

			first := mustPlan(t, l)
			if len(first.Steps) == 0 {
				t.Errorf("Plan = %+v; want steps", first)
			}
			filetest.WantTree(t, l.Home, before)
			if second := mustPlan(t, l); !reflect.DeepEqual(second, first) {
				t.Errorf("planned again: %+v; want the same, %+v", second, first)
			}
		})
	}
}

// Nothing is asked about the sign-in, and no step names it. The settings are
// read, for how long they keep transcripts.
func TestPlan_HasNothingToDoWithTheSignIn(t *testing.T) {
	for _, unshared := range []bool{true, false} {
		f, l := fakeHome(t)
		if !unshared {
			f.share(l)
			f.file(filepath.Join(l.Folder, historyFile), "mine")
		}
		for _, folder := range []string{l.Home, l.Main, l.Folder} {
			for _, name := range signInFiles {
				f.file(filepath.Join(folder, name), "secret")
			}
		}
		if unshared {
			delete(f.entries, l.Folder)
		}

		setup := planFake(t, f, l)
		Classify(l.Home, l.Folder, f)

		if len(setup.Steps) == 0 || len(f.asked) == 0 {
			t.Fatalf("Plan = %+v, and asked about %d paths; want steps", setup, len(f.asked))
		}
		for path := range f.asked {
			if slices.Contains(signInFiles, filepath.Base(path)) {
				t.Errorf("something was asked about %s", path)
			}
		}
		for path := range f.read {
			if slices.Contains(signInFiles, filepath.Base(path)) {
				t.Errorf("%s was read", path)
			}
		}
		for _, step := range setup.Steps {
			for _, path := range []string{step.Path, step.Target, step.Shared} {
				if slices.Contains(signInFiles, filepath.Base(path)) {
					t.Errorf("the step %q is about %s", step, path)
				}
			}
		}
	}
}

func TestOSFS_NamesHiddenFilesToo(t *testing.T) {
	folder := t.TempDir()
	if names, err := (OSFS{}).Names(folder); err != nil || len(names) != 0 {
		t.Errorf("Names of an empty folder = %v, %v; want none", names, err)
	}
	for _, name := range []string{".DS_Store", "desktop.ini", "moor"} {
		fileAt(t, filepath.Join(folder, name), "")
	}

	names, err := (OSFS{}).Names(folder)

	slices.Sort(names)
	if err != nil || !slices.Equal(names, []string{".DS_Store", "desktop.ini", "moor"}) {
		t.Errorf("Names = %v, %v; want all three", names, err)
	}
	if _, err := (OSFS{}).Names(filepath.Join(folder, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Names of a missing folder = %v; want fs.ErrNotExist", err)
	}
}

func TestOSFS_FollowsEveryLink(t *testing.T) {
	top := t.TempDir()
	folder, first, second := filepath.Join(top, "folder"), filepath.Join(top, "first"), filepath.Join(top, "second")
	folderAt(t, folder)
	linkAt(t, first, folder)
	linkAt(t, second, first)
	want, err := fspath.Inspect(folder)
	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{folder, first, second} {
		if got, err := (OSFS{}).Follow(path); err != nil || got != want {
			t.Errorf("Follow(%s) = %+v, %v; want the folder, %+v", path, got, err, want)
		}
	}
	filetest.Remove(t, folder)
	if _, err := (OSFS{}).Follow(second); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Follow of a link that leads nowhere = %v; want fs.ErrNotExist", err)
	}
	if _, err := (OSFS{}).Target(folder); err == nil || errors.Is(err, fslink.ErrNotALink) {
		t.Errorf("Target of a missing path = %v; want that it is missing", err)
	}
}

// LinkDir can make no junction there, which would come out only once the links
// before it are made.
func TestOSFS_DoesNotFollowToAVolumeWithoutADriveLetter(t *testing.T) {
	replace(t, &finalPath, func(string) (string, error) { return "", fspath.ErrNoDriveLetter })

	if got, err := (OSFS{}).Follow(t.TempDir()); !errors.Is(err, fspath.ErrNoDriveLetter) || got != (fspath.Entry{}) {
		t.Errorf("Follow = %+v, %v; want fspath.ErrNoDriveLetter", got, err)
	}
}

// Windows ignores the case of a path, and its programs write it as they like.
func TestPlan_AcceptsALinkWrittenInAnotherCase(t *testing.T) {
	skiptest.OnlyOn(t, "windows", "elsewhere Loadline takes two letter cases for two folders")
	l := newHome(t)
	setUp(t, l)
	account := filepath.Join(l.Folder, "skills")
	filetest.Remove(t, account)
	linkAt(t, account, strings.ToUpper(filepath.Join(l.Main, "skills")))
	if setup := mustPlan(t, l); !reflect.DeepEqual(setup, Setup{}) {
		t.Errorf("Plan = %+v; want nothing", setup)
	}

	filetest.Remove(t, filepath.Join(l.Main, "skills", "moor", "SKILL.md"))
	filetest.Remove(t, filepath.Join(l.Main, "skills", "moor"))
	filetest.Remove(t, filepath.Join(l.Main, "skills"))
	want := Setup{Steps: []Step{{Op: MakeDir, Path: filepath.Join(l.Main, "skills"), Mode: 0o700}}}
	if setup := mustPlan(t, l); !reflect.DeepEqual(setup, want) {
		t.Errorf("with nothing there yet, Plan = %+v; want %+v", setup, want)
	}
}

func TestLastName_TrimsATrailingSlash(t *testing.T) {
	// Windows takes '/' too.
	folder, name := lastName("a/b/")
	if name != "b" {
		t.Errorf("lastName(%q) name = %q; want %q", "a/b/", name, "b")
	}
	if folder != "a/" {
		t.Errorf("lastName(%q) folder = %q; want %q", "a/b/", folder, "a/")
	}
}
