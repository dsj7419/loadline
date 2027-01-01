package accountcmd_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// Windows gives such a drive no way back to the folder above the one that it
// stands for, so the link is no tie. It still leads out of the account's folder.
func TestAccountsRemove_NamesALinkToADriveThatStandsForAFolderInTheMainAccounts(t *testing.T) {
	f := usedAccount(t)
	f.folder(".claude/todos")
	t.Setenv("PATH", filepath.Join(os.Getenv("SystemRoot"), "System32"))
	drive := fspermtest.Subst(t, f.path(".claude/todos"))
	fspermtest.Junction(t, f.path(".claude-b/notes"), drive)

	got := f.mustRun("remove", "b")

	want := "left     " + f.path(".claude-b") + " in place: it holds the account's sign-in, its MCP servers and its own files.\n" +
		"Before you delete it, remove these links from it, but not what they lead to, because deleting it can also delete whatever that is by then:\n" +
		"  " + f.path(".claude-b/notes") + " leads to " + drive + "\n"
	if !strings.HasSuffix(got.stdout, want) {
		t.Errorf("stdout is\n%s\nwant it to end in\n%s", got.stdout, want)
	}
}

// The account can be back with its drive, and with links into the folder. What is
// known is said all the same, and after that how to come to an answer.
func TestAccountsRemove_SaysWhatItKnowsBesideAnAccountOnADriveThatIsAway(t *testing.T) {
	const (
		holds  = "left     HOME/.claude-b in place: it holds the account's sign-in, its MCP servers and its own files"
		cannot = holds + ". Loadline cannot tell whether something else needs it (REASON), so do not delete it before you have looked."
		tied   = "left     HOME/.claude-b in place. Do not delete it as it is, because it is still connected:\n"
		answer = " For an answer, bring back what is missing, or take an account that is gone for good out of config.json, and run this command again.\n"
		first  = "Before you delete it, remove these links from it, but not what they lead to, because deleting it can also delete whatever that is by then:\n"
		search = "these links lead to folders elsewhere, which Loadline does not search. Look there for links to HOME/.claude-b before you delete it:\n"
	)
	for _, tt := range []struct {
		name string
		away []string
		make func(f *accountsFixture)
		// want is how the command ends, and again how it does once the entries of
		// the accounts are gone. REASON is why they cannot be searched.
		want, again string
	}{
		{
			"alone",
			[]string{"claude-c"},
			func(*accountsFixture) {},
			cannot + answer,
			holds + ". Deleting it now deletes no file of ~/.claude or another account in config.json. If their settings or a CLAUDE.md name a file in it, change that first. Delete it yourself if you no longer need it.\n",
		},
		{
			"two of them",
			[]string{"claude-c", "claude-d"},
			func(*accountsFixture) {},
			cannot + answer,
			holds + ". Deleting it now deletes no file of ~/.claude or another account in config.json. If their settings or a CLAUDE.md name a file in it, change that first. Delete it yourself if you no longer need it.\n",
		},
		{
			"beside a link into the folder",
			[]string{"claude-c"},
			func(f *accountsFixture) {
				f.link(".claude/mine", ".claude-b/todos")
			},
			tied + "  HOME/.claude/mine leads to HOME/.claude-b/todos\nThere can be more, as Loadline cannot look everywhere (REASON)." + answer,
			tied + "  HOME/.claude/mine leads to HOME/.claude-b/todos\n",
		},
		{
			"beside a link that leads elsewhere",
			[]string{"claude-c"},
			func(f *accountsFixture) {
				f.link(".claude-b/notes", "big")
			},
			cannot + answer + first + "  HOME/.claude-b/notes leads to HOME/big\n",
			holds + ".\n" + first + "  HOME/.claude-b/notes leads to HOME/big\n",
		},
		{
			"beside one of the main account's that leads elsewhere",
			[]string{"claude-c"},
			func(f *accountsFixture) {
				f.link(".claude/mine", "big")
			},
			cannot + answer + "Besides, " + search + "  HOME/.claude/mine leads to HOME/big\n",
			holds + ". Loadline cannot tell whether something else needs it: " + search + "  HOME/.claude/mine leads to HOME/big\n",
		},
		{
			"beside all of them",
			[]string{"claude-c", "claude-d"},
			func(f *accountsFixture) {
				f.link(".claude/mine", ".claude-b/todos")
				f.link(".claude/other", "big")
				f.link(".claude-b/notes", "big")
			},
			tied + "  HOME/.claude/mine leads to HOME/.claude-b/todos\nThere can be more, as Loadline cannot look everywhere (REASON)." + answer +
				"Besides, " + search + "  HOME/.claude/other leads to HOME/big\n" + first + "  HOME/.claude-b/notes leads to HOME/big\n",
			tied + "  HOME/.claude/mine leads to HOME/.claude-b/todos\nThere can be more: " + search + "  HOME/.claude/other leads to HOME/big\n" +
				first + "  HOME/.claude-b/notes leads to HOME/big\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := usedAccount(t)
			f.folder("big")
			tt.make(f)
			drive := fspermtest.AwayDrive(t)
			accounts := []map[string]string{{"configDir": f.path(".claude-b"), "label": "B"}}
			var reasons []string
			warned := ""
			for _, name := range tt.away {
				label := strings.ToUpper(strings.TrimPrefix(name, "claude-"))
				accounts = append(accounts, map[string]string{"configDir": drive + name, "label": label})
				reason := drive + name + " cannot be searched, as " + drive + " is not there now"
				reasons = append(reasons, reason)
				warned += "loadline: warning: Loadline cannot tell whether account \"" + label + "\" goes through this one: " + reason + "\n"
			}
			config, err := json.Marshal(map[string]any{"accounts": accounts})
			if err != nil {
				t.Fatal(err)
			}
			f.configure(string(config))

			got := f.run("", "remove", "b", "--yes")
			f.configure(`{"accounts": []}`)
			again := f.mustRun("remove", "b")

			if got.code != 0 {
				t.Errorf("remove = %d; want 0", got.code)
			}
			mustEqual(t, "stderr", got.stderr, warned)
			f.wantEnd(got, strings.Replace(tt.want, "REASON", strings.Join(reasons, "; "), 1))
			f.wantEnd(again, tt.again)
		})
	}
}

// Each folder that the user may not list is one to look at.
func TestAccountsRemove_NamesEachFolderThatItMayNotList(t *testing.T) {
	f := usedAccount(t)
	f.link(".claude/mine", ".claude-b/todos")
	for _, name := range []string{".claude/locked1", ".claude/locked2"} {
		f.folder(name)
		fspermtest.SetAccessList(t, f.path(name), fspermtest.DenyListing(t))
	}

	got := f.mustRun("remove", "b")

	f.wantEnd(got, "left     HOME/.claude-b in place. Do not delete it as it is, because it is still connected:\n"+
		"  HOME/.claude/mine leads to HOME/.claude-b/todos\n"+
		"There can be more, as Loadline cannot look everywhere (open HOME/.claude/locked1: Access is denied.; open HOME/.claude/locked2: Access is denied.). "+
		"Look there too before you delete it.\n")
}
