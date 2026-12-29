package accountcmd_test

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// atQuestion does change while the question waits, and then answers y.
func atQuestion(change func()) io.Reader {
	done := false
	return readerFunc(func(p []byte) (int, error) {
		if !done {
			done = true
			change()
		}
		return copy(p, "y\n"), io.EOF
	})
}

// rename moves from to the name to, both in the home directory.
func (f *accountsFixture) rename(from, to string) {
	f.t.Helper()
	f.folder(filepath.Dir(filepath.FromSlash(to)))
	if err := os.Rename(f.path(from), f.path(to)); err != nil {
		f.t.Fatal(err)
	}
}

// folder makes the folder name in the home directory, unless it is there.
func (f *accountsFixture) folder(name string) {
	f.t.Helper()
	if err := os.MkdirAll(f.path(name), 0o700); err != nil {
		f.t.Fatal(err)
	}
}

// link makes the first of names a link to the folder that the second is, that
// one a link to the third, and so on to the last, which exists.
func (f *accountsFixture) link(names ...string) {
	f.t.Helper()
	for i := len(names) - 1; i > 0; i-- {
		f.folder(filepath.Dir(filepath.FromSlash(names[i-1])))
		fspermtest.LinkFolder(f.t, f.path(names[i-1]), f.path(names[i]))
	}
}

// circle makes name a link that leads to itself.
func (f *accountsFixture) circle(name string) {
	f.t.Helper()
	f.folder(name)
	f.link(name+"-made", name)
	f.remove(name)
	f.rename(name+"-made", name)
}

const (
	// transcript is one of the main account's, which it can always reach.
	transcript = ".claude/projects/harbor-api/session.jsonl"
	deletable  = "Delete it yourself"
)

// People keep a big folder elsewhere, and can have led the main account there
// through the account's folder. Then the link in it is the main account's way to
// its own transcripts.
func TestAccountsRemove_KeepsTheLinkThatTheMainAccountGoesThrough(t *testing.T) {
	for name, way := range map[string][]string{
		"directly":                {".claude/projects", ".claude-b/projects", "big/projects"},
		"through a third place":   {".claude/projects", "hub/projects", ".claude-b/projects", "big/projects"},
		"through a linked folder": {".claude/projects", "hub/b/projects", "big/projects"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.rename(".claude/projects", "big/projects")
			if slices.Contains(way, "hub/b/projects") {
				f.folder(".claude-b")
				f.link("hub/b", ".claude-b")
			}
			f.link(way...)
			f.mustRun("add", "b", "--purpose", "Client work", "--no-mcp")

			got := f.run("y\n", "remove", "b")

			if got.code != 1 || f.read(transcript) != "a transcript" {
				t.Errorf("remove = %d; want 1", got.code)
			}
			mustEqual(t, "stderr", got.stderr, "loadline: "+f.path(".claude-b/projects")+" is on the way from "+f.path(".claude/projects")+" to "+f.path("big/projects")+
				", so the main account would lose that, and Loadline leaves the link. Let "+f.path(".claude/projects")+" lead to "+f.path("big/projects")+" itself, and re-run.\n"+
				"loadline: \"B\" stays in "+f.configFile()+" until that is put right\n")
			wantHas(t, "stdout", got.stdout, "  unlinked skills\n")
			wantLacks(t, "stdout", got.stdout, "unlinked projects", deletable)

			// The advice is followed, and the rest goes.
			f.remove(".claude/projects")
			f.link(".claude/projects", "big/projects")
			again := f.run("y\n", "remove", "b")
			if again.code != 0 || again.stderr != "" || f.read(transcript) != "a transcript" {
				t.Errorf("with a link of its own, remove = %d, stderr %q; want 0 and none", again.code, again.stderr)
			}
			wantHas(t, "stdout", again.stdout, "  unlinked projects\n", f.configRemoved())
		})
	}
}

// The main account can come to go that way while the question waits.
func TestAccountsRemove_LooksForTheMainAccountsWayAgain(t *testing.T) {
	f := usedAccount(t)
	f.rename(".claude/projects", "big/projects")
	f.link(".claude/projects", "big/projects")

	got := f.runIn(t.Context(), atQuestion(func() {
		f.remove(".claude/projects")
		f.remove(".claude-b/projects")
		f.link(".claude/projects", ".claude-b/projects", "big/projects")
	}), "remove", "b")

	if got.code != 1 || f.read(transcript) != "a transcript" {
		t.Errorf("remove = %d; want 1", got.code)
	}
	wantHas(t, "stderr", got.stderr, "loadline: "+f.path(".claude-b/projects")+" is on the way from "+f.path(".claude/projects")+" to "+f.path("big/projects"),
		"the account is not taken apart yet")
	wantLacks(t, "stdout", got.stdout, deletable)
}

// The account's folder can become another one while the question waits, and the
// links in that belong to another account.
func TestAccountsRemove_LooksAtTheFolderItselfAgain(t *testing.T) {
	for name, to := range map[string]string{"the main account's": ".claude", "another account's": ".claude-c"} {
		t.Run(name, func(t *testing.T) {
			f := usedAccount(t)
			f.mustRun("add", "c", "--purpose", "Research", "--no-mcp")
			before := f.tree()

			got := f.runIn(t.Context(), atQuestion(func() {
				f.rename(".claude-b", "kept")
				f.link(".claude-b", to)
			}), "remove", "b")

			if got.code != 1 {
				t.Errorf("remove = %d; want 1", got.code)
			}
			wantHas(t, "stderr", got.stderr, "loadline: "+f.path(".claude-b")+" ")
			wantLacks(t, "stdout", got.stdout, deletable, "Done before that")
			f.remove(".claude-b")
			f.rename("kept", ".claude-b")
			f.wantTree(before)
		})
	}
}

// A folder can hold a link that the main account's way to its files goes through
// under any name.
func TestAccountsRemove_NamesTheWayThroughTheFolder(t *testing.T) {
	f := newAccountsFixture(t)
	f.rename(".claude/projects", "big/projects")
	f.link(".claude/projects", ".claude-b/store", "big/projects")
	f.mustRun("add", "b", "--purpose", "Client work", "--no-mcp")

	got := f.mustRun("remove", "b")

	wantHas(t, "stdout", got.stdout, "left     "+f.path(".claude-b")+" in place. Do not delete it as it is, because it is still connected:\n"+
		"  "+f.path(".claude/projects")+" leads to "+f.path(".claude-b/store")+", and from there to "+f.path("big/projects")+"\n")
	wantLacks(t, "stdout", got.stdout, deletable)
}

// What a folder elsewhere holds is not Loadline's to search, and it can hold a
// link back.
func TestAccountsRemove_SaysThatAFolderElsewhereCanLeadBack(t *testing.T) {
	f := usedAccount(t)
	f.write(".claude-b/mine/SKILL.md", "mine")
	f.rename(".claude/skills", "dotfiles/skills")
	f.link(".claude/skills", "dotfiles/skills")
	f.link("dotfiles/skills/mine", ".claude-b/mine")

	got := f.mustRun("remove", "b")

	if !strings.HasSuffix(got.stdout, "left     "+f.path(".claude-b")+" in place: it holds the account's sign-in, its MCP servers and its own files. "+
		"Loadline cannot tell whether something else needs it: these links lead to folders elsewhere, which Loadline does not search. "+
		"Look there for links to "+f.path(".claude-b")+" before you delete it:\n"+
		"  "+f.path(".claude/skills")+" leads to "+f.path("dotfiles/skills")+"\n") {
		t.Errorf("stdout ends in another way than with where to look:\n%s", got.stdout)
	}
	wantLacks(t, "stdout", got.stdout, deletable)
}

// Both kinds of reason not to delete the folder are said together.
func TestAccountsRemove_NamesTheFoldersElsewhereBesideTheTies(t *testing.T) {
	f := usedAccount(t)
	f.rename(".claude/skills", "dotfiles/skills")
	f.link(".claude/skills", "dotfiles/skills")
	f.link(".claude-b/notes", ".claude/projects/harbor-api")

	got := f.mustRun("remove", "b")

	if !strings.HasSuffix(got.stdout, "  "+f.path(".claude-b/notes")+" leads to "+f.path(".claude/projects/harbor-api")+"\n"+
		"There can be more: these links lead to folders elsewhere, which Loadline does not search. Look there for links to "+f.path(".claude-b")+" before you delete it:\n"+
		"  "+f.path(".claude/skills")+" leads to "+f.path("dotfiles/skills")+"\n") {
		t.Errorf("stdout ends in another way than with both:\n%s", got.stdout)
	}
	wantLacks(t, "stdout", got.stdout, deletable)
}

// wantEnd checks what got says from "left" on, with want as inHome takes it.
func (f *accountsFixture) wantEnd(got result, want string) {
	f.t.Helper()
	_, end, _ := strings.Cut(got.stdout, "left     ")
	mustEqual(f.t, "the end of stdout", "left     "+end, f.inHome(want))
}

// inHome returns text with the paths in it that begin with HOME in the home
// directory.
func (f *accountsFixture) inHome(text string) string {
	return regexp.MustCompile(`HOME/[^ ,\n]*[^ ,.\n]`).ReplaceAllStringFunc(text, func(path string) string {
		return f.path(strings.TrimPrefix(path, "HOME/"))
	})
}

// Some programs that delete a folder also delete what a link in it leads to. So
// every link that leads out of the account's folder to another one is named, also
// when that is on a drive that is not there now.
func TestAccountsRemove_NamesEveryLinkOutOfTheFolder(t *testing.T) {
	const (
		tied    = "left     HOME/.claude-b in place. Do not delete it as it is, because it is still connected:\n"
		holds   = "left     HOME/.claude-b in place: it holds the account's sign-in, its MCP servers and its own files"
		first   = "Before you delete it, remove these links from it, but not what they lead to, because deleting it can also delete whatever that is by then:\n"
		search  = "these links lead to folders elsewhere, which Loadline does not search. Look there for links to HOME/.claude-b before you delete it:\n"
		nothing = holds + ", and nothing connects it with ~/.claude or another account in config.json any more. Delete it yourself if you no longer need it.\n"
	)
	for _, tt := range []struct {
		name string
		make func(f *accountsFixture)
		// want is how the command ends, with HOME for the home directory.
		want string
	}{
		{"into another account", func(f *accountsFixture) {
			f.link(".claude-b/notes", ".claude-c/todos")
		}, tied + "  HOME/.claude-b/notes leads to HOME/.claude-c/todos\n"},
		{"to another account's folder itself", func(f *accountsFixture) {
			f.link(".claude-b/c", ".claude-c")
		}, tied + "  HOME/.claude-b/c leads to HOME/.claude-c\n"},
		{"into the main account's folder, which another account's is a link to", func(f *accountsFixture) {
			f.rename(".claude-c", "kept")
			f.link(".claude-c", ".claude")
			f.folder(".claude/todos")
			f.link(".claude-b/notes", ".claude/todos")
		}, tied + "  HOME/.claude-b/notes leads to HOME/.claude/todos\n"},
		{"through another account and on", func(f *accountsFixture) {
			f.link(".claude-c/store", "big")
			f.link(".claude-b/notes", ".claude-c/store")
		}, tied + "  HOME/.claude-b/notes leads to HOME/.claude-c/store, and from there to HOME/big\n" +
			"There can be more: " + search + "  HOME/.claude-c/store leads to HOME/big\n"},
		{"through another account into the main one", func(f *accountsFixture) {
			f.link(".claude-b/notes", ".claude-c/skills")
		}, tied + "  HOME/.claude-b/notes leads to HOME/.claude-c/skills, and from there to HOME/.claude/skills\n"},
		{"by a folder elsewhere into another account", func(f *accountsFixture) {
			f.link(".claude-b/notes", "hub", ".claude-c/todos")
		}, tied + "  HOME/.claude-b/notes leads to HOME/.claude-c/todos\n"},
		{"elsewhere", func(f *accountsFixture) {
			f.link(".claude-b/old/notes", "big")
		}, holds + ".\n" + first + "  HOME/.claude-b/old/notes leads to HOME/big\n"},
		{"elsewhere, where a link leads back into the main account's folder", func(f *accountsFixture) {
			f.link("big/skills", ".claude/skills")
			f.link(".claude-b/notes", "big")
		}, holds + ".\n" + first + "  HOME/.claude-b/notes leads to HOME/big\n"},
		{"inside the folder", func(f *accountsFixture) {
			f.link(".claude-b/notes", ".claude-b/todos")
		}, nothing},
		{"out of the folder and back into it", func(f *accountsFixture) {
			f.link(".claude-b/notes", "hub", ".claude-b/todos")
		}, nothing},
		{"to a folder elsewhere that is not there now", func(f *accountsFixture) {
			f.link(".claude-b/notes", "gone")
			f.remove("gone")
		}, holds + ".\n" + first + "  HOME/.claude-b/notes leads to HOME/gone\n"},
		{"to a folder inside that is not there any more", func(f *accountsFixture) {
			f.link(".claude-b/notes", ".claude-b/gone")
			f.remove(".claude-b/gone")
		}, nothing},
		{"into the folder that another account has not any more", func(f *accountsFixture) {
			f.link(".claude-b/notes", ".claude-c/todos")
			f.rename(".claude-c", "kept")
		}, holds + ".\n" + first + "  HOME/.claude-b/notes leads to HOME/.claude-c/todos\n"},
		{"several, and one of the main account's that leads elsewhere", func(f *accountsFixture) {
			f.link(".claude/mine", "dotfiles")
			f.link(".claude-b/away", "big")
			f.link(".claude-b/away-too", "big/projects")
			f.link(".claude-b/c", ".claude-c/todos")
			f.link(".claude-b/main", ".claude/projects")
			f.link(".claude-b/self", ".claude-b/todos")
		}, tied + "  HOME/.claude-b/c leads to HOME/.claude-c/todos\n" +
			"  HOME/.claude-b/main leads to HOME/.claude/projects\n" +
			"There can be more: " + search + "  HOME/.claude/mine leads to HOME/dotfiles\n" +
			first + "  HOME/.claude-b/away leads to HOME/big\n  HOME/.claude-b/away-too leads to HOME/big/projects\n"},
		{"elsewhere, as one of the main account's does", func(f *accountsFixture) {
			f.link(".claude/mine", "dotfiles")
			f.link(".claude-b/notes", "big")
		}, holds + ". Loadline cannot tell whether something else needs it: " + search + "  HOME/.claude/mine leads to HOME/dotfiles\n" +
			first + "  HOME/.claude-b/notes leads to HOME/big\n"},
		{"into another account, and elsewhere", func(f *accountsFixture) {
			f.link(".claude-b/c", ".claude-c/todos")
			f.link(".claude-b/notes", "big")
		}, tied + "  HOME/.claude-b/c leads to HOME/.claude-c/todos\n" + first + "  HOME/.claude-b/notes leads to HOME/big\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := usedAccount(t)
			f.mustRun("add", "c", "--purpose", "Research", "--no-mcp")
			for _, folder := range []string{".claude-c/todos", "big/projects", "dotfiles", "gone", ".claude-b/gone"} {
				f.folder(folder)
			}
			tt.make(f)

			got := f.mustRun("remove", "b")

			f.wantEnd(got, tt.want)
		})
	}
}

// The rest is searched all the same.
func TestAccountsRemove_SaysWhatItKnowsBesideWhatItCannotSearch(t *testing.T) {
	const tie = "left     HOME/.claude-b in place. Do not delete it as it is, because it is still connected:\n" +
		"  HOME/.claude/mine leads to HOME/.claude-b/todos\n" +
		"There can be more, as Loadline cannot look everywhere ("
	const (
		cannot = "loadline: warning: Loadline cannot tell whether account \"C\" goes through this one: "
		look   = " Look there too before you delete it.\n"
		answer = " For an answer, bring back what is missing, or take an account that is gone for good out of config.json, and run this command again.\n"
	)
	for _, tt := range []struct {
		name string
		make func(f *accountsFixture)
		// warning is all of stderr.
		warning, want string
	}{
		{"an account's folder is a link to what is not there", func(f *accountsFixture) {
			f.rename(".claude-c", "kept/c")
			f.link(".claude-c", "kept/c")
			f.rename("kept", "moved")
		}, "loadline: warning: Loadline cannot tell whether account \"C\" goes through this one: HOME/.claude-c cannot be searched, as HOME/kept/c is not there now\n", tie + "HOME/.claude-c cannot be searched, as HOME/kept/c is not there now). " +
			"For an answer, bring back what is missing, or take an account that is gone for good out of config.json, and run this command again.\n"},
		{"a link in an account's folder leads in a circle", func(f *accountsFixture) {
			f.circle(".claude-c/loop")
		}, "loadline: warning: Loadline cannot tell whether account \"C\" goes through this one: HOME/.claude-c/loop leads in a circle\n", tie + "HOME/.claude-c/loop leads in a circle)." + look},
		{
			"one that leads in a circle beside one through the folder", func(f *accountsFixture) {
				f.circle(".claude-c/loop")
				f.link(".claude-c/ours", ".claude-b/skills")
			}, "loadline: warning: account \"C\" goes through this one: HOME/.claude-c/ours leads to HOME/.claude-b/skills, and from there to HOME/.claude/skills. " +
				"Such a way is cut when Loadline takes out the links here. Let these lead to where they end themselves, and then run this command.\n" +
				"loadline: warning: Loadline cannot tell whether more of account \"C\" goes through this one: HOME/.claude-c/loop leads in a circle\n",
			strings.Replace(tie, "There can", "  HOME/.claude-c/ours leads to HOME/.claude-b/skills\nThere can", 1) + "HOME/.claude-c/loop leads in a circle)." + look,
		},
		{"a link in the folder leads in a circle", func(f *accountsFixture) {
			f.circle(".claude-b/loop")
		}, "", tie + "HOME/.claude-b/loop leads in a circle)." + look},
		{"links in two accounts lead in a circle", func(f *accountsFixture) {
			f.circle(".claude/loop")
			f.circle(".claude-c/loop")
		}, cannot + "HOME/.claude-c/loop leads in a circle\n", tie + "HOME/.claude/loop leads in a circle; HOME/.claude-c/loop leads in a circle)." + look},
		{
			"four reasons, one of them an account that is not there", func(f *accountsFixture) {
				f.mustRun("add", "d", "--purpose", "Drafts", "--no-mcp")
				f.rename(".claude-d", "kept/d")
				f.link(".claude-d", "kept/d")
				f.rename("kept", "moved")
				for _, name := range []string{".claude-b/loop", ".claude/loop", ".claude-c/loop"} {
					f.circle(name)
				}
			}, cannot + "HOME/.claude-c/loop leads in a circle\n" +
				strings.Replace(cannot, `"C"`, `"D"`, 1) + "HOME/.claude-d cannot be searched, as HOME/kept/d is not there now\n",
			tie + "HOME/.claude-d cannot be searched, as HOME/kept/d is not there now; HOME/.claude-b/loop leads in a circle; HOME/.claude/loop leads in a circle; and 1 more)." + answer,
		},
		{
			"five links in one account lead in a circle", func(f *accountsFixture) {
				for _, name := range []string{"1", "2", "3", "4", "5"} {
					f.circle(".claude-c/" + name)
				}
			}, cannot + "HOME/.claude-c/1 leads in a circle; HOME/.claude-c/2 leads in a circle; HOME/.claude-c/3 leads in a circle; and 2 more\n",
			tie + "HOME/.claude-c/1 leads in a circle; HOME/.claude-c/2 leads in a circle; HOME/.claude-c/3 leads in a circle; and 2 more)." + look,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := usedAccount(t)
			f.mustRun("add", "c", "--purpose", "Research", "--no-mcp")
			f.link(".claude/mine", ".claude-b/todos")
			tt.make(f)

			got := f.run("", "remove", "b", "--yes")

			f.wantEnd(got, tt.want)
			mustEqual(t, "stderr", got.stderr, f.inHome(tt.warning))
		})
	}
}

// Claude Code can keep a link to a file in its folder. A link to a file goes
// alone, whatever it leads to.
func TestAccountsRemove_SaysNothingOfLinksToFiles(t *testing.T) {
	f := usedAccount(t)
	f.write(".claude-b/debug/one.txt", "a log")
	f.write("elsewhere.txt", "a file")
	fspermtest.Symlink(t, f.path(".claude-b/debug/latest"), f.path(".claude-b/debug/one.txt"))
	fspermtest.Symlink(t, f.path(".claude-b/debug/gone"), f.path(".claude-b/debug/two.txt"))
	fspermtest.Symlink(t, f.path(".claude-b/debug/away"), f.path("elsewhere.txt"))

	got := f.mustRun("remove", "b")

	if !strings.HasSuffix(got.stdout, f.leftLine()) {
		t.Errorf("stdout ends in another way than with %q:\n%s", f.leftLine(), got.stdout)
	}
}

// Another account can be set up on this one's links, by hand.
func TestAccountsRemove_WarnsOfAnotherAccountThatGoesThroughThisOne(t *testing.T) {
	f := usedAccount(t)
	for _, name := range accountsetup.SharedDirs {
		f.link(".claude-c/"+name, ".claude-b/"+name)
	}
	f.mustRun("add", "c", "--purpose", "Research", "--no-mcp")
	f.mustRun("add", "d", "--purpose", "Drafts", "--no-mcp")
	before := f.tree()
	through := f.path(".claude-c/skills") + " leads to " + f.path(".claude-b/skills") + ", and from there to " + f.path(".claude/skills")

	dry := f.run("", "remove", "b", "--dry-run")
	declined := f.run("n\n", "remove", "b")

	for _, got := range []result{dry, declined} {
		wantHas(t, "stderr", got.stderr, "loadline: warning: account \"C\" goes through this one: ", through,
			". Such a way is cut when Loadline takes out the links here. Let these lead to where they end themselves, and then run this command.\n")
		wantLacks(t, "stderr", got.stderr, `"D"`)
	}
	f.wantTree(before)

	got := f.run("y\n", "remove", "b")

	wantHas(t, "stdout", got.stdout, "left     "+f.path(".claude-b")+" in place. Do not delete it as it is, because it is still connected:\n",
		"  "+f.path(".claude-c/skills")+" leads to "+f.path(".claude-b/skills")+"\n")
	wantLacks(t, "stdout", got.stdout, deletable)
}

// What cannot be followed in another account's folder could lead here.
func TestAccountsRemove_SaysWhenItCannotTellWhereAnotherAccountGoes(t *testing.T) {
	f := usedAccount(t)
	f.mustRun("add", "c", "--purpose", "Research", "--no-mcp")
	f.circle(".claude-c/loop")

	got := f.run("y\n", "remove", "b")

	if got.code != 0 {
		t.Errorf("remove = %d; want 0", got.code)
	}
	wantHas(t, "stderr", got.stderr, "loadline: warning: Loadline cannot tell whether account \"C\" goes through this one: ")
	wantHas(t, "stdout", got.stdout, " Loadline cannot tell whether something else needs it (", "), so do not delete it before you have looked.\n")
	wantLacks(t, "stdout", got.stdout, deletable)
}

// The settings can change while the question waits. Then the account would delete
// the main account's transcripts too early.
func TestAccountsAdd_LooksAtTheRetentionTimeAgain(t *testing.T) {
	const (
		year    = `{"cleanupPeriodDays": 365}`
		changed = ": the settings have changed since Loadline looked"
	)
	for _, tt := range []struct {
		name, shared, own string
		change            func(f *accountsFixture)
		// says has MAIN and OWN for the two files.
		says string
	}{
		{"the shared value is set", `{}`, "", func(f *accountsFixture) { f.write(".claude/settings.json", year) }, "OWN has no cleanupPeriodDays, which means 30 days, and MAIN sets it to 365" + changed},
		{
			"the shared value is raised", `{"cleanupPeriodDays": 60}`, "", func(f *accountsFixture) { f.write(".claude/settings.json", year) },
			"OWN sets cleanupPeriodDays to 60, and MAIN sets it to 365" + changed,
		},
		{"the account's value goes", year, year, func(f *accountsFixture) { f.write(".claude-b/settings.json", `{}`) }, "OWN has no cleanupPeriodDays, which means 30 days, and MAIN sets it to 365" + changed},
		{"the account's settings go", year, year, func(f *accountsFixture) { f.remove(".claude-b/settings.json") }, "OWN has no cleanupPeriodDays, which means 30 days, and MAIN sets it to 365" + changed},
		{"the shared settings break", year, year, func(f *accountsFixture) { f.write(".claude/settings.json", `{`) }, "MAIN cannot be read by Loadline (it is not valid JSON)"},
		{"the account's settings break", year, year, func(f *accountsFixture) { f.write(".claude-b/settings.json", `{`) }, "OWN cannot be read by Loadline (it is not valid JSON)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.write(".claude/settings.json", tt.shared)
			if tt.own != "" {
				f.write(".claude-b/settings.json", tt.own)
			}

			got := f.runIn(t.Context(), atQuestion(func() { tt.change(f) }), "add", "b", "--purpose", "Client work", "--no-mcp")

			for _, name := range []string{"projects", "file-history"} {
				if _, err := os.Lstat(f.path(".claude-b/" + name)); err == nil {
					t.Errorf("%s is linked", name)
				}
			}
			if got.code != 1 || len(f.config().Accounts) != 1 {
				t.Errorf("add = %d, and the accounts are %+v; want 1, and Main alone", got.code, f.config().Accounts)
			}
			broken := !strings.HasSuffix(tt.says, changed)
			advice := goesOn
			if broken {
				tt.says += ", so Loadline cannot tell how long transcripts are kept"
				advice = goesOnOnceRight
			}
			mustEqual(t, "stderr", got.stderr, "loadline: "+f.path(".claude-b/projects")+" is not linked: "+
				strings.NewReplacer("MAIN", f.path(".claude/settings.json"), "OWN", f.path(".claude-b/settings.json")).Replace(tt.says)+"\n"+
				"loadline: the account is not set up yet, and "+f.configFile()+" is as it was."+advice)

			// The advice is followed.
			if broken {
				f.write(".claude/settings.json", year)
				f.write(".claude-b/settings.json", year)
			}
			f.mustRun("add", "b", "--purpose", "Client work", "--no-mcp")
			wantHas(t, "the account's settings", f.read(".claude-b/settings.json"), "365")
			f.read(".claude-b/projects/harbor-api/session.jsonl")
		})
	}
}
