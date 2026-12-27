package accountcmd_test

import (
	"io"
	"os"
	"path/filepath"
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
