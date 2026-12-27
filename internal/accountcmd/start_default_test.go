package accountcmd_test

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/fakeclaude"
)

// defaultSpellings are paths of the default account's folder other than the one
// that Claude Code uses. Each prepares the computer and returns the path.
func defaultSpellings() map[string]func(t *testing.T, f *startFixture) string {
	usual := func(f *startFixture) string { return filepath.Join(f.home, ".claude") }
	spellings := map[string]func(t *testing.T, f *startFixture) string{}
	for kind, link := range folderLinks {
		spellings["a "+kind+" to it"] = func(t *testing.T, f *startFixture) string {
			t.Helper()
			return link(t, f, usual(f))
		}
		spellings["below a "+kind+" to the home directory"] = func(t *testing.T, f *startFixture) string {
			t.Helper()
			return filepath.Join(link(t, f, f.home), ".claude")
		}
		spellings["its real path with a home directory that is a "+kind] = func(t *testing.T, f *startFixture) string {
			t.Helper()
			physical := usual(f)
			f.home = link(t, f, f.home)
			f.env["HOME"], f.env["USERPROFILE"] = f.home, f.home
			return physical
		}
	}
	for kind, name := range otherNames {
		spellings[kind] = func(t *testing.T, f *startFixture) string {
			t.Helper()
			return name(t, usual(f))
		}
	}
	return spellings
}

// With CLAUDE_CONFIG_DIR set, even to the folder it uses anyway, Claude Code
// keeps its state in another file, and doesn't know the user's MCP servers.
func TestStart_TheDefaultAccountByAnotherPath(t *testing.T) {
	for name, spell := range defaultSpellings() {
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			path := spell(t, f)
			f.configure(map[string]any{"accounts": []map[string]string{
				{"configDir": path, "label": "Main"},
				{"configDir": "~/.claude-work", "label": "Work", "purpose": "Client work"},
				{"configDir": "~/.claude-team", "label": "Team"},
			}})
			f.env["CLAUDE_CONFIG_DIR"] = path

			checkRan(t, f.start(f.main, "-p", "x"), plain(f.main, "-p", "x"), "loadline: account Main\n")
			checkRan(t, f.start(f.work), f.on(".claude-work", f.work), "loadline: account Work (Client work)\n")

			// The config can name that folder twice, but by one key only once.
			if config.ResolveConfigDir(path, f.home) == config.ResolveConfigDir("", f.home) {
				return
			}
			f.configure(map[string]any{
				"accounts": []map[string]string{{"configDir": "~/.claude", "label": "Main"}, {"configDir": path, "label": "Second"}},
				"projects": []map[string]string{project(f.main, "Main"), project(f.work, "Second")},
			})
			checkRan(t, f.start(f.main), plain(f.main), "loadline: account Main\n")
			checkRan(t, f.start(f.work), plain(f.work), "loadline: account Second\n")
		})
	}
}

// The server knows an account by the path in its config, or by the one that a
// session's CLAUDE_CONFIG_DIR gave.
func TestPoll_TheDefaultAccountByAnotherPath(t *testing.T) {
	for name, spell := range defaultSpellings() {
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			path := spell(t, f)
			for name, value := range f.env {
				t.Setenv(name, value)
			}
			t.Setenv("CLAUDE_CONFIG_DIR", path)
			t.Setenv(fakeclaude.StdoutVar, "[]")
			client := claudecli.Client{R: claudecli.Exec{Path: claudeStandIn(t), DefaultDir: config.ResolveConfigDir("", f.home)}}
			poll := func(configDir string) fakeclaude.Report {
				t.Helper()
				report := filepath.Join(t.TempDir(), "report")
				t.Setenv(fakeclaude.ReportVar, report)
				if _, err := client.Agents(t.Context(), config.AccountSetting{ConfigDir: configDir}.Dir(f.home), time.Now()); err != nil {
					t.Fatal(err)
				}
				return fakeclaude.ReadReport(t, report)
			}

			if got := poll(path); got.ConfigDirSet {
				t.Errorf("claude was given CLAUDE_CONFIG_DIR=%s, want none for its default folder", got.ConfigDir)
			}
			if got, want := poll("~/.claude-work"), config.ResolveConfigDir(filepath.Join(f.home, ".claude-work"), f.home); got.ConfigDir != string(want) {
				t.Errorf("claude was given CLAUDE_CONFIG_DIR=%s for another account, want %s", got.ConfigDir, want)
			}
		})
	}
}

// entryInAdvice is the entry of accounts that a refusal says to add.
var entryInAdvice = regexp.MustCompile(`to name the default account, add (\{.*?\}) to accounts`)

// A user who has added one account finds only that in the config. The default
// one has no label there, and so nothing to name it by.
func TestStart_SaysHowToNameTheDefaultAccount(t *testing.T) {
	for name, tc := range map[string]struct {
		others   []map[string]string // the other accounts
		account  string              // that of the project f.none
		override string
		refused  string
	}{
		"a folder that could be in a project": {account: "-", refused: "which can be the default one"},
		"a project":                           {account: "Main", refused: `projects[1].account "Main" names no account; the accounts with labels are "Work"`},
		"a project without an account":        {account: "", refused: "projects[1].account must not be empty"},
		"the variable":                        {account: "-", override: "Main", refused: `LOADLINE_ACCOUNT "Main" names no account; the accounts with labels are "Work"`},
		"another account has the usual label": {
			others:  []map[string]string{{"configDir": "~/.claude-team", "label": "main"}},
			account: "Mine", refused: `projects[1].account "Mine" names no account; the accounts with labels are "Work", "main"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newStartFixture(t)
			accounts := append([]map[string]string{{"configDir": "~/.claude-work", "label": "Work"}}, tc.others...)
			projects := []map[string]string{project(f.work, "Work")}
			if tc.account != "-" {
				projects = append(projects, project(f.none, tc.account))
			}
			if tc.override != "" {
				f.env["LOADLINE_ACCOUNT"] = tc.override
			}
			f.configureBroken(map[string]any{"accounts": accounts, "projects": projects})

			got := f.startAs(asLostPhysical, f.none)

			checkRefused(t, got, 125, tc.refused)
			advice := entryInAdvice.FindStringSubmatch(got.stderr)
			if advice == nil {
				t.Fatalf("start said\n%s\nwant it to say how to name the default account", got.stderr)
			}
			var entry map[string]string
			if err := json.Unmarshal([]byte(advice[1]), &entry); err != nil {
				t.Fatalf("the entry in the advice, %s: %v", advice[1], err)
			}
			f.configure(map[string]any{
				"accounts": append(accounts, entry),
				"projects": []map[string]string{project(f.work, "Work"), project(f.none, entry["label"])},
			})
			delete(f.env, "LOADLINE_ACCOUNT")
			checkRan(t, f.startAs(asLostPhysical, f.none), plain(f.none), "loadline: account "+entry["label"]+"\n")
			f.env["LOADLINE_ACCOUNT"] = entry["label"]
			checkRan(t, f.start(f.work), plain(f.work), "loadline: account "+entry["label"]+", from LOADLINE_ACCOUNT\n")
		})
	}
}

func TestStart_SaysThatTheDefaultAccountHasNoLabel(t *testing.T) {
	const advice = "to name the default account, give accounts[1] a label"
	f := newStartFixture(t)
	f.configure(map[string]any{
		"accounts": []map[string]string{{"configDir": "~/.claude-work", "label": "Work"}, {"configDir": "~/.claude"}},
		"projects": []map[string]string{project(f.work, "Work")},
	})

	checkRefused(t, f.startAs(asLostPhysical, f.none), 125, advice)
	checkRefused(t, f.startAs(asLost, f.none), 125, advice)
	f.env["LOADLINE_ACCOUNT"] = "Main"
	checkRefused(t, f.start(f.none), 125, advice)
}
