package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// accountsIn returns a config of one account for each folder, with the labels
// A, B and so on.
func accountsIn(t *testing.T, folders ...string) string {
	t.Helper()
	entries := make([]string, len(folders))
	for i, folder := range folders {
		entries[i] = fmt.Sprintf(`{"configDir":%s,"label":"%c"}`, q(t, folder), 'A'+i)
	}
	return `{"accounts":[` + strings.Join(entries, ",") + `]}`
}

// linkedFolder returns a home directory that is there, with the folder name in
// it, and a link outside of it that leads to that folder.
func linkedFolder(t *testing.T, name string) (home, link string) {
	t.Helper()
	home, link = t.TempDir(), filepath.Join(t.TempDir(), "link")
	fspermtest.LinkFolder(t, link, makeFolder(t, home, name))
	return home, link
}

// One folder listed twice would show one account as two.
func TestEditAccounts_KnowTheFolderBehindALink(t *testing.T) {
	home, link := linkedFolder(t, ".claude-b")
	folder := filepath.Join(home, ".claude-b")
	account := func(configDir, rest string) string {
		return `{"accounts":[{"configDir":"~/other"},{"configDir":` + q(t, configDir) + rest + `}]}`
	}
	for name, tt := range map[string]struct{ listed, given string }{
		"the link is listed": {listed: link, given: folder},
		"the link is listed, the folder given from the home":  {listed: link, given: "~/.claude-b"},
		"the folder is listed":                                {listed: folder, given: link},
		"the folder is listed as it is from the home, with ~": {listed: "~/.claude-b", given: link},
	} {
		t.Run(name, func(t *testing.T) {
			given := config.AccountSetting{ConfigDir: tt.given, Label: "B", Purpose: "Clients"}
			after := account(tt.listed, `,"label":"B","purpose":"Clients"`)
			for _, before := range []string{account(tt.listed, `,"label":"B"`), account(tt.listed, "")} {
				out, change, err := config.AddAccount([]byte(before), given, home)
				if err != nil {
					t.Fatal(err)
				}
				assertEdit(t, before, string(out), change, after, config.AccountUpdated)
			}

			out, removed, err := config.RemoveAccount([]byte(after), given.Dir(home), home)
			if want := `{"accounts":[{"configDir":"~/other"}]}`; string(out) != want || !removed || err != nil {
				t.Errorf("RemoveAccount(%s) = %s, %t, %v; want %s", after, out, removed, err, want)
			}
		})
	}
}

// The entry that an error names can have another path than the user gave.
func TestEditAccounts_ErrorsSayThatTwoPathsAreOneFolder(t *testing.T) {
	home, link := linkedFolder(t, ".claude-b")
	const contents = `{"accounts":[{"configDir":"~/.claude-b","label":"Work"}],"projects":[{"path":"~/work","account":"Work"}]}`
	key := config.AccountSetting{ConfigDir: link}.Dir(home)

	assertAddRefusedAt(t, home, contents, config.AccountSetting{ConfigDir: link, Label: "B"}, config.ErrLabelDiffers,
		fmt.Sprintf(`"B" is not the account's label, which is "Work": accounts[0] "~/.claude-b", the same folder as %q`, link))
	assertRemoveRefusedAt(t, home, contents, key, config.ErrAccountInUse,
		fmt.Sprintf(`"Work" is in use by projects[0] "~/work": accounts[0] "~/.claude-b", the same folder as %q`, key))
}

// The entry with the folder as it is given is the one that is meant, whatever
// other entries lead there.
func TestEditAccounts_TakeTheEntryWithTheSameKeyFirst(t *testing.T) {
	top := t.TempDir()
	folder, link := makeFolder(t, top, "folder"), filepath.Join(top, "link")
	fspermtest.LinkFolder(t, link, folder)
	entry := func(folder, rest string) string { return `{"configDir":` + q(t, folder) + `,` + rest + `}` }
	list := func(entries ...string) string { return `{"accounts":[` + strings.Join(entries, ",") + `]}` }
	linked, meant, updated := entry(link, `"label":"Link"`), entry(folder, `"label":"B"`), entry(folder, `"label":"B","purpose":"Clients"`)
	for name, tt := range map[string]struct{ before, added string }{
		"it is the first":  {list(meant, linked), list(updated, linked)},
		"it is the second": {list(linked, meant), list(linked, updated)},
	} {
		t.Run(name, func(t *testing.T) {
			out, change := mustAdd(t, tt.before, config.AccountSetting{ConfigDir: folder, Label: "B", Purpose: "Clients"})

			assertEdit(t, tt.before, out, change, tt.added, config.AccountUpdated)
			if got, want := mustRemove(t, tt.before, folder), list(linked); got != want {
				t.Errorf("RemoveAccount(%s) leaves %s, want %s", tt.before, got, want)
			}
		})
	}
}

func TestEditAccounts_RefuseToGuessAmongLinks(t *testing.T) {
	top := t.TempDir()
	folder, first, second := makeFolder(t, top, "folder"), filepath.Join(top, "first"), filepath.Join(top, "second")
	fspermtest.LinkFolder(t, first, folder)
	fspermtest.LinkFolder(t, second, folder)
	contents := accountsIn(t, first, makeFolder(t, top, "other"), second)
	want := fmt.Sprintf("several accounts lead to the folder %q: accounts[0] %q, accounts[2] %q; "+
		"only one entry in accounts can stand for a folder, so take out the others", dirOf(folder), first, second)

	assertAddRefused(t, contents, config.AccountSetting{ConfigDir: folder, Label: "A"}, nil, want)
	assertRemoveRefused(t, contents, dirOf(folder), nil, want)
	if account, found, err := mustLoad(t, contents).AccountAt(dirOf(folder), home); err == nil || err.Error() != want || found || account.ConfigDir != "" {
		t.Errorf("AccountAt = %+v, %t, error\n%v\nwant no account and\n%s", account, found, err, want)
	}
}

// The folder of an account can be gone before its entry is.
func TestEditAccounts_KnowAFolderThatIsGoneByItsKey(t *testing.T) {
	top := t.TempDir()
	gone, link := filepath.Join(top, "gone"), filepath.Join(top, "link")
	brokenLink(t, link)
	before := accountsIn(t, link, gone)

	out, change := mustAdd(t, before, config.AccountSetting{ConfigDir: gone, Label: "B", Purpose: "Clients"})

	assertEdit(t, before, out, change, strings.Replace(before, `"label":"B"`, `"label":"B","purpose":"Clients"`, 1), config.AccountUpdated)
	if got, want := mustRemove(t, before, gone), accountsIn(t, link); got != want {
		t.Errorf("RemoveAccount(%s) leaves %s, want %s", before, got, want)
	}
	if got, want := mustRemove(t, before, link), `{"accounts":[{"configDir":`+q(t, gone)+`,"label":"B"}]}`; got != want {
		t.Errorf("RemoveAccount(%s) leaves %s, want %s", before, got, want)
	}
}

// A caller that asks for the account first, for its label or its purpose, gets
// the one that the edits then change.
func TestConfig_AccountAt(t *testing.T) {
	home, link := linkedFolder(t, ".claude-b")
	fspermtest.LinkFolder(t, filepath.Join(home, ".claude-c"), makeFolder(t, home, "c"))
	contents := `{"accounts":[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-b","label":"B","purpose":"Old"},` +
		`{"configDir":"~/c","label":"C"},{"configDir":"~/.claude-c","label":"Link"},{"configDir":"~/.claude-gone"}]}`
	cfg := loadAt(t, home, contents)
	for name, tt := range map[string]struct {
		given string
		want  int
	}{
		"as it is listed":                   {given: "~/.claude-b", want: 1},
		"by its path":                       {given: filepath.Join(home, ".claude-b") + "/", want: 1},
		"by a link":                         {given: link, want: 1},
		"a folder that a link leads to too": {given: "~/c", want: 2},
		"a link that is listed itself":      {given: "~/.claude-c", want: 3},
		"a folder that is gone":             {given: "~/.claude-gone", want: 4},
	} {
		t.Run(name, func(t *testing.T) {
			dir := config.AccountSetting{ConfigDir: tt.given}.Dir(home)

			account, found, err := cfg.AccountAt(dir, home)
			if err != nil || !found || account.ConfigDir != cfg.Accounts[tt.want].ConfigDir || account.Label != cfg.Accounts[tt.want].Label {
				t.Fatalf("AccountAt(%s) = %+v, %t, %v; want accounts[%d]", dir, account, found, err, tt.want)
			}

			label := account.Label
			if label == "" {
				label = "New"
			}
			added, _, err := config.AddAccount([]byte(contents), config.AccountSetting{ConfigDir: tt.given, Label: label, Purpose: "Changed"}, home)
			if err != nil {
				t.Fatal(err)
			}
			for i, a := range loadAt(t, home, string(added)).Accounts {
				if changed := a.Purpose == "Changed"; changed != (i == tt.want) {
					t.Errorf("AddAccount leaves accounts[%d] as %+v, want accounts[%d] alone changed", i, a, tt.want)
				}
			}
			removed, _, err := config.RemoveAccount([]byte(contents), dir, home)
			if err != nil {
				t.Fatal(err)
			}
			want := slices.Delete(slices.Clone(cfg.Accounts), tt.want, tt.want+1)
			if got := loadAt(t, home, string(removed)).Accounts; fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("RemoveAccount leaves %+v, want %+v", got, want)
			}
		})
	}
	t.Run("none", func(t *testing.T) {
		account, found, err := cfg.AccountAt(config.AccountSetting{ConfigDir: "~/.claude-new"}.Dir(home), home)
		if err != nil || found || account.ConfigDir != "" {
			t.Errorf("AccountAt = %+v, %t, %v; want none", account, found, err)
		}
	})
	t.Run("the main account by a link", func(t *testing.T) {
		home, link := linkedFolder(t, ".claude")

		account, found, err := loadAt(t, home, contents).AccountAt(config.AccountSetting{ConfigDir: link}.Dir(home), home)
		if err != nil || !found || account.Label != "Main" {
			t.Errorf("AccountAt = %+v, %t, %v; want the main account", account, found, err)
		}
	})
}

func TestConfig_FoldersListedTwice(t *testing.T) {
	top := t.TempDir()
	path := func(name string) string { return filepath.Join(top, name) }
	makeFolder(t, top, "b")
	makeFolder(t, top, "c")
	fspermtest.LinkFolder(t, path("to-b"), path("b"))
	fspermtest.LinkFolder(t, path("to-c"), path("c"))
	fspermtest.LinkFolder(t, path("to-to-c"), path("to-c"))
	brokenLink(t, path("broken"))
	lead := func(folder, entries string, names ...string) string {
		args := []any{dirOf(path(folder))}
		for _, name := range names {
			args = append(args, path(name))
		}
		return fmt.Sprintf("%q: "+entries, args...)
	}
	for name, tt := range map[string]struct{ listed, want []string }{
		"each once": {
			listed: []string{"b", "to-c"},
		},
		"a folder and a link to it": {
			listed: []string{"b", "c", "to-b"},
			want:   []string{lead("b", "accounts[0] %q, accounts[2] %q", "b", "to-b")},
		},
		"two folders, one of them by links alone": {
			listed: []string{"to-c", "b", "to-to-c", "to-b"},
			want: []string{
				lead("to-c", "accounts[0] %q, accounts[2] %q", "to-c", "to-to-c"),
				lead("b", "accounts[1] %q, accounts[3] %q", "b", "to-b"),
			},
		},
		"three times": {
			listed: []string{"to-to-c", "c", "to-c"},
			want:   []string{lead("to-to-c", "accounts[0] %q, accounts[1] %q, accounts[2] %q", "to-to-c", "c", "to-c")},
		},
		"folders that can't be looked at": {
			listed: []string{"gone", "broken", "gone-too"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var folders, want, got []string
			for _, folder := range tt.listed {
				folders = append(folders, path(folder))
			}
			if runtime.GOOS != "darwin" {
				for _, twice := range tt.want {
					want = append(want, "several accounts lead to the folder "+twice+
						"; only one entry in accounts can stand for a folder, so take out the others")
				}
			}

			for _, err := range mustLoad(t, accountsIn(t, folders...)).FoldersListedTwice(home) {
				got = append(got, err.Error())
			}

			if !slices.Equal(got, want) {
				t.Errorf("FoldersListedTwice =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// loadAt is mustLoad with a home directory of its own.
func loadAt(t *testing.T, home, contents string) config.Config {
	t.Helper()
	cfg, err := config.Load(writeConfig(t, contents), home)
	if err != nil {
		t.Fatalf("Load(%s): %v", contents, err)
	}
	return cfg
}

// mainAccount is an entry of the main account that somebody took care of.
const mainAccount = `{"configDir":"~/.claude","label":"Main","purpose":"Own projects","plan":"Ultra","dailyBudgetUSD":5}`

// Whoever adds or removes the account b, whose folder is a link to the main
// account's, doesn't mean the main account.
func TestEditAccounts_RefuseAFolderThatLeadsToTheMainAccount(t *testing.T) {
	home := t.TempDir()
	fspermtest.LinkFolder(t, filepath.Join(home, ".claude-b"), makeFolder(t, home, ".claude"))
	key := config.AccountSetting{ConfigDir: "~/.claude-b"}.Dir(home)
	for name, contents := range map[string]string{
		"it is listed":                   `{"accounts":[` + mainAccount + `]}`,
		"it is listed without a label":   `{"accounts":[{"configDir":"~/.claude"}]}`,
		"a project names it":             `{"accounts":[` + mainAccount + `],"projects":[{"path":"~/work","account":"Main"}]}`,
		"it isn't listed":                `{"port":9000}`,
		"it is listed by the link alone": `{"accounts":[{"configDir":"~/.claude-b","label":"B"}]}`,
		"it is listed by both":           `{"accounts":[` + mainAccount + `,{"configDir":"~/.claude-b","label":"B"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			for _, label := range []string{"B", "Main"} {
				assertAddRefusedAt(t, home, contents, config.AccountSetting{ConfigDir: "~/.claude-b", Label: label, Purpose: "Clients"},
					config.ErrMainAccount, `"~/.claude-b" is the same folder as ~/.claude, the main account's folder`)
			}
			assertRemoveRefusedAt(t, home, contents, key,
				config.ErrMainAccount, fmt.Sprintf(`%q is the same folder as ~/.claude, the main account's folder`, key))
		})
	}
}

func TestRemoveAccount_NeverTakesOutTheMainAccount(t *testing.T) {
	want := fmt.Sprintf(`%q is the main account's folder`, dirOf("~/.claude"))
	for _, contents := range []string{
		`{"accounts":[` + mainAccount + `]}`,
		`{"accounts":[{"configDir":` + q(t, abs(".claude")) + `}],"projects":[]}`,
		`{"accounts":[` + mainAccount + `],"projects":[{"path":"~/work","account":"Main"}]}`,
		`{"port":9000}`,
	} {
		assertRemoveRefused(t, contents, dirOf("~/.claude"), config.ErrMainAccount, want)
	}
	if _, removed, err := config.RemoveAccount(nil, dirOf("~/.claude"), home); err == nil || err.Error() != want || removed {
		t.Errorf("RemoveAccount from no file = %t, %v; want %s", removed, err, want)
	}
}

// A user can keep ~/.claude itself elsewhere. Its entry is the main
// account's by either path.
func TestEditAccounts_TheMainAccountsFolderIsALink(t *testing.T) {
	home := t.TempDir()
	elsewhere := makeFolder(t, t.TempDir(), "dotfiles", "claude")
	fspermtest.LinkFolder(t, filepath.Join(home, ".claude"), elsewhere)
	before := `{"accounts":[{"configDir":` + q(t, elsewhere) + `,"label":"Main"}]}`

	out, change, err := config.AddAccount([]byte(before), config.AccountSetting{ConfigDir: "~/.claude", Label: "Main", Purpose: "Own projects"}, home)
	if err != nil {
		t.Fatal(err)
	}
	assertEdit(t, before, string(out), change, strings.Replace(before, `"Main"`, `"Main","purpose":"Own projects"`, 1), config.AccountUpdated)

	const same = `%q is the same folder as ~/.claude, the main account's folder`
	assertAddRefusedAt(t, home, before, config.AccountSetting{ConfigDir: elsewhere, Label: "Main"}, config.ErrMainAccount, fmt.Sprintf(same, elsewhere))
	assertRemoveRefusedAt(t, home, before, dirOf(elsewhere), config.ErrMainAccount, fmt.Sprintf(same, dirOf(elsewhere)))
	key := config.ResolveConfigDir("", home)
	assertRemoveRefusedAt(t, home, before, key, config.ErrMainAccount, fmt.Sprintf(`%q is the main account's folder`, key))
}

// The main account can be listed and changed by its own folder, whether that
// is there yet or not.
func TestAddAccount_TakesTheMainAccountsOwnFolder(t *testing.T) {
	home := t.TempDir()
	for _, there := range []bool{false, true} {
		if there {
			if err := os.Mkdir(filepath.Join(home, ".claude"), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		for _, configDir := range []string{"~/.claude", filepath.Join(home, ".claude")} {
			given := config.AccountSetting{ConfigDir: configDir, Label: "Main", Purpose: "Own projects"}

			out, change, err := config.AddAccount([]byte(`{}`), given, home)
			if err != nil || change != config.AccountAdded {
				t.Errorf("AddAccount(%+v) = change %d, %v; want it added", given, change, err)
				continue
			}
			given.Purpose = "Another"
			if _, change, err := config.AddAccount(out, given, home); err != nil || change != config.AccountUpdated {
				t.Errorf("AddAccount(%+v) = change %d, %v; want it updated", given, change, err)
			}
		}
	}
}
