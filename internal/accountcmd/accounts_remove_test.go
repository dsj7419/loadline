package accountcmd_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/accountcmd"
	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// usedAccount is newAccountsFixture with an account b that has been used: it has
// a sign-in, settings and an earlier history of its own.
func usedAccount(t *testing.T) *accountsFixture {
	t.Helper()
	f := newAccountsFixture(t)
	f.mustRun("add", "b", "--purpose", "Client work")
	for name, content := range map[string]string{
		".credentials.json": "account b's sign-in", "settings.json": `{"model": "sonnet"}`, "todos/1.json": "[]",
		"history.jsonl.unlinked-20260101-120000-A": "account b's earlier prompts",
	} {
		f.write(".claude-b/"+name, content)
	}
	return f
}

// removalSteps are the lines that say what of the account b is taken out, but for
// its config entry.
func (f *accountsFixture) removalSteps() string {
	f.t.Helper()
	lines := ""
	for _, name := range append(slices.Clone(accountsetup.SharedDirs), "history.jsonl") {
		lines += "  unlinked " + name + "\n"
	}
	for _, launcher := range accountsetup.Launchers(f.layout()) {
		lines += "  removed  " + launcher.Path + "\n"
	}
	return lines
}

func (f *accountsFixture) configRemoved() string {
	return "  config   \"B\" taken out of " + f.configFile() + "\n"
}

// leftLine is what the command ends with when the folder can go.
func (f *accountsFixture) leftLine() string {
	return "left     " + f.path(".claude-b") + " in place: it holds the account's sign-in, its MCP servers and its own files, " +
		"and nothing connects it with ~/.claude or another account in config.json any more. " +
		"Delete it yourself if you no longer need it.\n"
}

// detachedFrom is before, a tree, without the links and the launchers of the
// account b. Loadline's own folder is left out of it.
func (f *accountsFixture) detachedFrom(before map[string]string) map[string]string {
	f.t.Helper()
	want := maps.Clone(before)
	maps.DeleteFunc(want, func(name, _ string) bool { return strings.HasPrefix(name, "loadline/") })
	for _, name := range append(slices.Clone(accountsetup.SharedDirs), "history.jsonl") {
		delete(want, "home/.claude-b/"+name)
	}
	for _, launcher := range accountsetup.Launchers(f.layout()) {
		delete(want, "home/.local/bin/"+filepath.Base(launcher.Path))
	}
	return want
}

// wantHome checks that the home directory holds what want says.
func (f *accountsFixture) wantHome(want map[string]string) {
	f.t.Helper()
	now := f.tree()
	maps.DeleteFunc(now, func(name, _ string) bool { return strings.HasPrefix(name, "loadline/") })
	if !maps.Equal(now, want) {
		f.t.Errorf("the home directory holds\n%v\nwant\n%v", now, want)
	}
}

func TestAccountsRemove_DetachesAndKeepsEveryFile(t *testing.T) {
	f := usedAccount(t)
	before := f.tree()

	got := f.run("", "remove", "b", "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("remove = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	mustEqual(t, "stdout", got.stdout, "Planned for account \"B\" (Client work), nothing is changed yet:\n"+
		f.removalSteps()+f.configRemoved()+closeSessionsLine+configReadLine+f.leftLine())
	f.wantHome(f.detachedFrom(before))
	if accounts := f.config().Accounts; len(accounts) != 1 || accounts[0].Label != "Main" {
		t.Errorf("the accounts are %+v; want Main alone", accounts)
	}
}

func TestAccountsRemove_DryRunWritesNothing(t *testing.T) {
	f := usedAccount(t)
	before := f.tree()
	got := f.run("", "remove", "b", "--dry-run")
	if got.code != 0 || got.stderr != "" {
		t.Errorf("remove = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	wantHas(t, "stdout", got.stdout, f.removalSteps()+f.configRemoved(), "Dry run: nothing was written.\n")
	wantLacks(t, "stdout", got.stdout, "left ", "Delete")
	f.wantTree(before)
}

func TestAccountsRemove_AsksFirst(t *testing.T) {
	f := usedAccount(t)
	before := f.tree()
	for _, answer := range []string{"n\n", "\n", "", "all\n"} {
		got := f.run(answer, "remove", "b")
		if got.code != 1 || got.stderr != "" {
			t.Errorf("%q: remove = %d, stderr %q; want 1 and none", answer, got.code, got.stderr)
		}
		wantHas(t, "stdout", got.stdout, closeSessionsLine+"Remove these? [y/N] ", "Nothing was changed.\n")
		wantLacks(t, "stdout", got.stdout, "left ", "Delete")
		f.wantTree(before)
	}

	ctx, cancel := context.WithCancel(t.Context())
	got := f.runIn(ctx, readerFunc(func(p []byte) (int, error) { cancel(); return copy(p, "y\n"), io.EOF }), "remove", "b")
	if got.code != 1 || got.stderr != "loadline: interrupted; nothing was changed, so run the command again\n" {
		t.Errorf("interrupted, remove = %d, stderr %q; want 1 and that nothing was changed", got.code, got.stderr)
	}
	f.wantTree(before)

	if got := f.run("yes\n", "remove", "b"); got.code != 0 || got.stderr != "" {
		t.Errorf("remove = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	f.wantHome(f.detachedFrom(before))
}

func TestAccountsRemove_LeavesARealFolderWhereALinkWas(t *testing.T) {
	f := usedAccount(t)
	f.remove(".claude-b/skills")
	f.write(".claude-b/skills/mine.md", "mine")
	before := f.tree()

	got := f.run("", "remove", "b", "--yes")

	if got.code != 1 {
		t.Errorf("remove = %d; want 1", got.code)
	}
	mustEqual(t, "stderr", got.stderr, ""+
		"loadline: "+f.path(".claude-b/skills")+" is a folder that holds mine.md, and not a link to "+f.path(".claude/skills")+
		", so Loadline leaves it. Move it aside and re-run.\n"+
		"loadline: \"B\" stays in "+f.configFile()+" until that is put right\n")
	wantLacks(t, "stdout", got.stdout, "skills", "config  ", "left ", "Delete")
	want := f.detachedFrom(before)
	want["home/.claude-b/skills"] = before["home/.claude-b/skills"]
	f.wantHome(want)
	if len(f.config().Accounts) != 2 {
		t.Errorf("the accounts are %+v; want B among them", f.config().Accounts)
	}

	// Nothing but the folder is left to say, and that is no success.
	left := f.tree()
	for _, flag := range []string{"--yes", "--dry-run"} {
		got := f.run("", "remove", "b", flag)
		if got.code != 1 || !strings.Contains(got.stderr, f.path(".claude-b/skills")+" is a folder") {
			t.Errorf("remove %s = %d, stderr %q; want 1 and what is in the way", flag, got.code, got.stderr)
		}
		wantLacks(t, "stdout", got.stdout, "Planned", "left ", "Delete")
		f.wantTree(left)
	}

	// The advice is followed, and the rest goes.
	if err := os.Rename(f.path(".claude-b/skills"), f.path(".claude-b/my-skills")); err != nil {
		t.Fatal(err)
	}
	again := f.mustRun("remove", "b")
	wantHas(t, "stdout", again.stdout, f.configRemoved(), f.leftLine())
}

func TestAccountsRemove_HasNoDeleteFolderFlag(t *testing.T) {
	f := usedAccount(t)
	before := f.tree()
	got := f.run("y\n", "remove", "b", "--delete-folder")
	if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "flag provided but not defined: --delete-folder") {
		t.Errorf("remove = %d, stdout %q, stderr %q; want 2", got.code, got.stdout, got.stderr)
	}
	f.wantTree(before)
}

func TestAccountsRemove_WorksForAFolderConfigDoesNotList(t *testing.T) {
	f := usedAccount(t)
	f.configure(`{"accounts": [{"configDir": "~/.claude", "label": "Main"}]}`)
	before := f.tree()

	got := f.mustRun("remove", "b")

	mustEqual(t, "stdout", got.stdout, "Planned for account b, nothing is changed yet:\n"+f.removalSteps()+closeSessionsLine+f.leftLine())
	f.wantHome(f.detachedFrom(before))
}

func TestAccountsRemove_RefusesWhileProjectsNameIt(t *testing.T) {
	f := usedAccount(t)
	f.configure(`{
		"accounts": [{"configDir": "~/.claude", "label": "Main"}, {"configDir": "~/.claude-b", "label": "B"}],
		"projects": [{"path": "~/code/**", "account": "b"}]
	}`)
	before := f.tree()

	got := f.run("y\n", "remove", "b", "--yes")

	if got.code != 1 || got.stdout != "" {
		t.Errorf("remove = %d, stdout %q; want 1 and none", got.code, got.stdout)
	}
	mustEqual(t, "stderr", got.stderr, "loadline: "+f.configFile()+": \"B\" is in use by projects[0] \"~/code/**\": accounts[1] \"~/.claude-b\". "+
		"Give these folders to another account in config.json, and run the command again. Nothing was changed\n")
	f.wantTree(before)
}

func TestAccountsRemove_LeavesALauncherItDidNotMake(t *testing.T) {
	f := usedAccount(t)
	launcher := accountsetup.Launchers(f.layout())[0].Path
	f.write(".local/bin/"+filepath.Base(launcher), "mine")
	before := f.tree()

	got := f.run("", "remove", "b", "--yes")

	if got.code != 0 {
		t.Errorf("remove = %d; want 0", got.code)
	}
	mustEqual(t, "stderr", got.stderr, "loadline: warning: "+launcher+" is not as Loadline writes it; leaving it alone\n")
	want := f.detachedFrom(before)
	want["home/.local/bin/"+filepath.Base(launcher)] = "a file that holds mine"
	f.wantHome(want)
}

// While the config names the account, the next run finds what is left of it.
func TestAccountsRemove_ConfigEntryGoesLast(t *testing.T) {
	stopped := errors.New("stopped here")
	count := strings.Count(newAccountsFixture(t).removalSteps(), "\n")
	for done := range count {
		t.Run(fmt.Sprintf("stopped after %d steps", done), func(t *testing.T) {
			f := usedAccount(t)
			before, config := f.tree(), f.read("../loadline/config.json")
			t.Run("stopped", func(t *testing.T) {
				accountcmd.SetAccountSteps(t, func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error) {
					applied, err := accountsetup.Apply(ctx, steps[:min(done, len(steps))])
					return applied, errors.Join(err, stopped)
				})
				got := f.run("", "remove", "b", "--yes")
				if got.code != 1 {
					t.Errorf("remove = %d; want 1", got.code)
				}
				mustEqual(t, "stderr", got.stderr, "loadline: stopped here\n"+
					"loadline: the account is not taken apart yet, and "+f.configFile()+" is as it was."+goesOnOnceRight)
				if done > 0 {
					wantHas(t, "stdout", got.stdout, "Done before that:\n  unlinked skills\n")
				}
				wantLacks(t, "stdout", got.stdout, "left ", "Delete")
			})
			if f.read("../loadline/config.json") != config {
				t.Error("the config was written before the rest was done")
			}

			got := f.mustRun("remove", "b")
			wantHas(t, "stdout", got.stdout, f.configRemoved(), f.leftLine())
			f.wantHome(f.detachedFrom(before))
		})
	}
}

func TestAccountsRemove_KeepsAConfigThatChangedMeanwhile(t *testing.T) {
	f := usedAccount(t)
	accountcmd.SetAccountSteps(t, func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error) {
		f.configure(`{"accounts": [{"configDir": "~/.claude-b", "label": "Second"}]}`)
		return accountsetup.Apply(ctx, steps)
	})

	got := f.run("", "remove", "b", "--yes")

	mustEqual(t, "stderr", got.stderr, "loadline: "+f.configFile()+": the file changed after it was read\n"+
		"loadline: the account shares nothing any more, but is still entered in "+f.configFile()+"."+goesOn)
	if accounts := f.config().Accounts; got.code != 1 || len(accounts) != 1 || accounts[0].Label != "Second" {
		t.Errorf("remove = %d, and the accounts are %+v; want 1, and the edit kept", got.code, accounts)
	}
	wantLacks(t, "stdout", got.stdout, "left ", "Delete")
}

// Only of a folder that nothing leads out of or into may a text say that it can
// be deleted.
func TestAccountsRemove_InvitesNobodyToDeleteWhatIsStillConnected(t *testing.T) {
	f := usedAccount(t)
	fspermtest.LinkFolder(t, f.path(".claude-b/notes"), f.path(".claude/projects/harbor-api"))
	if err := os.Mkdir(f.path(".claude-b/mine"), 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.LinkFolder(t, f.path(".claude/theirs"), f.path(".claude-b/mine"))

	got := f.run("", "remove", "b", "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("remove = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	if !strings.HasSuffix(got.stdout, "left     "+f.path(".claude-b")+" in place. Do not delete it as it is, because it is still connected:\n"+
		"  "+f.path(".claude-b/notes")+" leads to "+f.path(".claude/projects/harbor-api")+"\n"+
		"  "+f.path(".claude/theirs")+" leads to "+f.path(".claude-b/mine")+"\n") {
		t.Errorf("stdout ends in another way than with what still connects the folders:\n%s", got.stdout)
	}
	wantLacks(t, "stdout", got.stdout, "Delete it yourself")
}

// Nobody can follow a link that leads to itself.
func TestAccountsRemove_SaysWhenItCannotTellWhatIsConnected(t *testing.T) {
	f := usedAccount(t)
	f.circle(".claude-b/loop")

	got := f.mustRun("remove", "b")

	last := got.stdout[strings.LastIndex(strings.TrimSuffix(got.stdout, "\n"), "\n")+1:]
	wantHas(t, "the last line", last,
		"left     "+f.path(".claude-b")+" in place: it holds the account's sign-in, its MCP servers and its own files. "+
			"Loadline cannot tell whether something else needs it (", "), so do not delete it before you have looked.\n")
}

func TestAccountsRemove_WithNothingLeftToRemove(t *testing.T) {
	f := usedAccount(t)
	f.mustRun("remove", "b")
	before := f.tree()

	got := f.run("", "remove", "b")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("remove = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	mustEqual(t, "stdout", got.stdout, "Nothing left to remove for account b.\n"+f.leftLine())
	f.wantTree(before)

	got = f.run("y\n", "remove", "zz")
	if got.code != 1 || got.stdout != "" {
		t.Errorf("remove = %d, stdout %q; want 1 and none", got.code, got.stdout)
	}
	mustEqual(t, "stderr", got.stderr, "loadline: there is no account zz: "+f.path(".claude-zz")+" does not exist, and neither "+f.configFile()+
		" nor ~/.local/bin has anything of it\n")
	f.wantTree(before)

	// What has a launcher's name there and is not one is somebody's own.
	f.write(".local/bin/"+filepath.Base(accountsetup.Launchers(f.layout())[0].Path), "mine")
	f.rename(".claude-b", "kept")
	got = f.run("y\n", "remove", "b")
	mustEqual(t, "stderr", got.stderr, "loadline: warning: "+accountsetup.Launchers(f.layout())[0].Path+" is not as Loadline writes it; leaving it alone\n"+
		"loadline: there is no account b: "+f.path(".claude-b")+" does not exist, and "+f.configFile()+" has nothing of it\n")
}

// A launcher can hold notes of the user's.
func TestAccountsRemove_LeavesALauncherWithACommentOfTheUsers(t *testing.T) {
	f := usedAccount(t)
	launcher := accountsetup.Launchers(f.layout())[0]
	name := ".local/bin/" + filepath.Base(launcher.Path)
	mark := map[accountsetup.LauncherKind]string{accountsetup.CmdLauncher: "rem", accountsetup.ShLauncher: "#"}[launcher.Kind]
	f.write(name, string(launcher.Content)+mark+" my notes\n")
	before := f.tree()
	wantHas(t, "stdout", f.run("", "add", "b", "--yes").stdout, "Nothing left to do")

	got := f.run("", "remove", "b", "--yes")

	if got.code != 0 {
		t.Errorf("remove = %d; want 0", got.code)
	}
	mustEqual(t, "stderr", got.stderr, "loadline: warning: "+launcher.Path+" is not as Loadline writes it; leaving it alone\n")
	want := f.detachedFrom(before)
	want["home/"+name] = before["home/"+name]
	f.wantHome(want)
}

// The number that add gave the account for the shared transcripts counts for its
// own ones afterwards.
func TestAccountsRemove_TellsOfAShortRetentionTimeThatStays(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude/settings.json", `{"cleanupPeriodDays": 7}`)
	f.mustRun("add", "b", "--purpose", "x", "--no-mcp")
	note := "Note: " + f.path(".claude-b/settings.json") + " sets cleanupPeriodDays to 7, and that stays: "

	wantHas(t, "stdout", f.run("n\n", "remove", "b").stdout, "Planned for account", note, "Remove these? [y/N] ")
	f.mustRun("remove", "b")
	wantHas(t, "stdout", f.mustRun("remove", "b").stdout, "Nothing left to remove for account b.\n", note, "left     ")
	wantHas(t, "the account's settings", f.read(".claude-b/settings.json"), "7")
}

// The names in a folder are anybody's.
func TestAccountsRemove_ShowsNamesAsText(t *testing.T) {
	f := usedAccount(t)
	f.link(".claude-b/a\u202eb", ".claude/skills")
	got := f.mustRun("remove", "b")
	wantHas(t, "stdout", got.stdout, f.path(".claude-b/ab")+" leads to "+f.path(".claude/skills")+"\n")
	wantLacks(t, "stdout", got.stdout, "\u202e")
}

// The folder can be gone already, and the entry and the launchers left.
func TestAccountsRemove_WithoutAFolder(t *testing.T) {
	f := newAccountsFixture(t)
	f.configure(`{"accounts": [{"configDir": "~/.claude", "label": "Main"}, {"configDir": "~/.claude-b", "label": "B"}]}`)

	got := f.mustRun("remove", "b")

	mustEqual(t, "stdout", got.stdout, "Planned for account \"B\", nothing is changed yet:\n"+f.configRemoved()+configReadLine)
	if len(f.config().Accounts) != 1 {
		t.Errorf("the accounts are %+v; want Main alone", f.config().Accounts)
	}
}

func TestAccountsRemove_NeverTheMainAccount(t *testing.T) {
	f := newAccountsFixture(t)
	fspermtest.LinkFolder(t, f.path(".claude-b"), f.path(".claude"))
	f.configure(`{}`)
	before := f.tree()
	got := f.run("y\n", "remove", "b", "--yes")
	if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "is the same folder as ~/.claude, the default account's folder. Nothing was changed\n") {
		t.Errorf("remove = %d, stdout %q, stderr %q; want 1, and why", got.code, got.stdout, got.stderr)
	}
	f.wantTree(before)
}

// The launchers go also when claude is not there any more.
func TestAccountsRemove_WithoutClaude(t *testing.T) {
	f := usedAccount(t)
	if err := os.Remove(f.claude()); err != nil {
		t.Fatal(err)
	}
	before := f.tree()
	f.mustRun("remove", "b")
	f.wantHome(f.detachedFrom(before))
}
