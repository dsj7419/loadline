package config_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/jsonedit"
	"github.com/dsj7419/loadline/internal/textdiff"
)

// accountB is the account most tests add.
var accountB = config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B", Purpose: "Client <work> & more"}

// dirOf returns the key of an account's folder, spelled as a config file has it.
func dirOf(configDir string) domain.ConfigDir {
	return config.AccountSetting{ConfigDir: configDir}.Dir(home)
}

func mustAdd(t *testing.T, contents string, a config.AccountSetting) (string, config.AccountChange) {
	t.Helper()
	out, change, err := config.AddAccount([]byte(contents), a, home)
	if err != nil {
		t.Fatalf("AddAccount(%s): %v", contents, err)
	}
	return string(out), change
}

func mustRemove(t *testing.T, contents, configDir string) string {
	t.Helper()
	out, removed, err := config.RemoveAccount([]byte(contents), dirOf(configDir), home)
	if err != nil || !removed {
		t.Fatalf("RemoveAccount(%s, %s) = removed %t, %v; want it gone", contents, configDir, removed, err)
	}
	return string(out)
}

// assertEdit fails the test unless out, the result of an edit of contents, and
// its kind are the ones wanted.
func assertEdit(t *testing.T, contents, out string, change config.AccountChange, want string, wantChange config.AccountChange) {
	t.Helper()
	if out != want || change != wantChange {
		t.Errorf("AddAccount(%s)\n= change %d, %q\nwant change %d, %q", contents, change, out, wantChange, want)
	}
}

// assertAddRefused fails the test unless AddAccount returns the error want, an
// error that is kind if there is one, and nothing to write.
func assertAddRefused(t *testing.T, contents string, a config.AccountSetting, kind error, want string) {
	t.Helper()
	assertAddRefusedAt(t, home, contents, a, kind, want)
}

func assertAddRefusedAt(t *testing.T, home, contents string, a config.AccountSetting, kind error, want string) {
	t.Helper()
	out, change, err := config.AddAccount([]byte(contents), a, home)
	if err == nil || err.Error() != want || (kind != nil && !errors.Is(err, kind)) {
		t.Errorf("AddAccount(%s, %+v): error\n%v\nwant\n%s", contents, a, err, want)
	}
	if out != nil || change != config.AccountUnchanged {
		t.Errorf("AddAccount(%s, %+v) = %q, change %d, want nothing", contents, a, out, change)
	}
}

func assertRemoveRefused(t *testing.T, contents string, dir domain.ConfigDir, kind error, want string) {
	t.Helper()
	assertRemoveRefusedAt(t, home, contents, dir, kind, want)
}

func assertRemoveRefusedAt(t *testing.T, home, contents string, dir domain.ConfigDir, kind error, want string) {
	t.Helper()
	out, removed, err := config.RemoveAccount([]byte(contents), dir, home)
	if err == nil || err.Error() != want || (kind != nil && !errors.Is(err, kind)) {
		t.Errorf("RemoveAccount(%s, %s): error\n%v\nwant\n%s", contents, dir, err, want)
	}
	if out != nil || removed {
		t.Errorf("RemoveAccount(%s, %s) = %q, %t, want nothing", contents, dir, out, removed)
	}
}

// The edits have to find every key that Load finds.
func TestLoad_ReadsAKeyInAnyLetterCase(t *testing.T) {
	want := config.Defaults()
	want.Accounts = []config.AccountSetting{{ConfigDir: "~/.claude", Label: "Main", Purpose: "Own projects"}}
	want.Projects = []config.ProjectSetting{{Path: "~/work", Account: "Main"}}
	for name, contents := range map[string]string{
		"capitals": `{"ACCOUNTS":[{"CONFIGDIR":"~/.claude","LABEL":"Main","PURPOSE":"Own projects"}],"PROJECTS":[{"PATH":"~/work","ACCOUNT":"Main"}]}`,
		"small letters": `{"accounts":[{"configdir":"~/.claude","label":"Main","purpose":"Own projects"}],` +
			`"projects":[{"path":"~/work","account":"Main"}]}`,
		"letters that fold to them": "{\"account\u017f\":[{\"configDir\":\"~/.claude\",\"label\":\"Main\",\"purpo\u017fe\":\"Own projects\"}]," +
			"\"project\u017f\":[{\"path\":\"~/work\",\"account\":\"Main\"}]}",
		"escapes": `{"\u0041ccounts":[{"config\u0044ir":"~/.claude","\u006cabel":"Main","p\u0075rpose":"Own projects"}],` +
			`"\u0070rojects":[{"path":"~/work","account":"Main"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if got := mustLoad(t, contents); !reflect.DeepEqual(got, want) {
				t.Errorf("Load(%s) = %+v, want %+v", contents, got, want)
			}
		})
	}
}

// Of two spellings of a key in one object the last counts, whichever they are,
// and of a list nothing is merged. A null leaves what another key than a list
// had before it, and two objects are merged.
func TestLoad_OfTwoSpellingsOfAKeyTheLastCounts(t *testing.T) {
	const a, b = `[{"configDir":"~/.claude-a","label":"A","purpose":"First"}]`, `[{"configDir":"~/.claude-b"}]`
	accountA := config.AccountSetting{ConfigDir: "~/.claude-a", Label: "A", Purpose: "First"}
	for contents, want := range map[string][]config.AccountSetting{
		`{"accounts":` + a + `,"Accounts":` + b + `}`: {{ConfigDir: "~/.claude-b"}},
		`{"Accounts":` + b + `,"accounts":` + a + `}`: {accountA},
		`{"accounts":` + a + `,"Accounts":null}`:      nil,

		`{"accounts":[{"configDir":"~/.claude-a","ConfigDir":"~/.claude-b"}]}`: {{ConfigDir: "~/.claude-b"}},
		`{"accounts":[{"ConfigDir":"~/.claude-b","configDir":"~/.claude-a"}]}`: {{ConfigDir: "~/.claude-a"}},

		`{"accounts":[{"configDir":"~/.claude-a","label":"A","Label":"B","Purpose":"First","purpose":"Second"}]}`: {
			{ConfigDir: "~/.claude-a", Label: "B", Purpose: "Second"},
		},
		`{"accounts":[{"configDir":"~/.claude-a","label":"A","Label":null,"Purpose":"First","purpose":null}]}`: {accountA},
	} {
		if got := mustLoad(t, contents).Accounts; !reflect.DeepEqual(got, want) {
			t.Errorf("Load(%s) reads the accounts %+v, want %+v", contents, got, want)
		}
	}

	for contents, want := range map[string]config.AlertSettings{
		`{"alerts":{"weeklyPct":1,"contextPct":3},"Alerts":{"contextPct":2}}`: {WeeklyPct: 1, ContextPct: 2, NeedsYouSeconds: 20},
		`{"alerts":{"weeklyPct":1},"Alerts":null}`:                            {WeeklyPct: 1, ContextPct: 85, NeedsYouSeconds: 20},
		`{"alerts":{"weeklyPct":1,"WeeklyPct":2,"weeklypct":null}}`:           {WeeklyPct: 2, ContextPct: 85, NeedsYouSeconds: 20},
	} {
		if got := mustLoad(t, contents).Alerts; got != want {
			t.Errorf("Load(%s) reads the alerts %+v, want %+v", contents, got, want)
		}
	}

	const first, last = `[{"path":"~/play","account":"Main"},{"path":"~/code","account":"Work"}]`, `[{"path":"~/work","account":"Work"}]`
	for _, contents := range []string{
		`{` + fiveAccounts + `,"projects":` + first + `,"Projects":` + last + `}`,
		`{` + fiveAccounts + `,"Projects":` + first + `,"projects":` + last + `}`,
		`{` + fiveAccounts + `,"projects":[{"path":"~/play","Path":"~/work","Account":"Main","account":"Work"}]}`,
	} {
		want := []config.ProjectSetting{{Path: "~/work", Account: "Work"}}
		if got := mustLoad(t, contents).Projects; !reflect.DeepEqual(got, want) {
			t.Errorf("Load(%s) reads the projects %+v, want %+v", contents, got, want)
		}
	}
}

func TestAddAccount_ToNoFile(t *testing.T) {
	out, change, err := config.AddAccount(nil, accountB, home)

	const want = `{
  "accounts": [
    {
      "configDir": "~/.claude-b",
      "label": "B",
      "purpose": "Client <work> & more"
    }
  ]
}
`
	if err != nil || string(out) != want || change != config.AccountAdded {
		t.Errorf("AddAccount to no file = change %d, %v\n%s\nwant change %d and\n%s", change, err, out, config.AccountAdded, want)
	}
}

func TestAddAccount_AppendsKeepingLayout(t *testing.T) {
	for _, name := range []string{"plain", "crlf_bom", "oneline", "no_accounts"} {
		t.Run(name, func(t *testing.T) {
			read := func(which string) string {
				data, err := os.ReadFile(filepath.Join("testdata", "edit", name+which+".json"))
				if err != nil {
					t.Fatal(err)
				}
				return string(data)
			}
			before, want := read(".in"), read(".out")
			if name == "crlf_bom" && (!strings.HasPrefix(before, "\xef\xbb\xbf") || !strings.Contains(before, "\r\n")) {
				t.Fatal("the fixture has lost its byte-order mark or its line endings")
			}

			out, change := mustAdd(t, before, accountB)

			if out != want || change != config.AccountAdded {
				t.Errorf("AddAccount: change %d, want %d, and the difference to the file wanted is\n%s",
					change, config.AccountAdded, textdiff.Unified(name, []byte(want), []byte(out)))
			}
			if back := mustRemove(t, out, accountB.ConfigDir); back != before {
				t.Errorf("RemoveAccount leaves\n%s", textdiff.Unified(name, []byte(before), []byte(back)))
			}
		})
	}
}

// What a new entry holds, and what it leaves out.
func TestAddAccount_WritesWhatIsGiven(t *testing.T) {
	for name, tt := range map[string]struct {
		account config.AccountSetting
		want    string
	}{
		"no purpose":         {config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B"}, `{"configDir":"~/.claude-b","label":"B"}`},
		"a blank purpose":    {config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B", Purpose: " \t"}, `{"configDir":"~/.claude-b","label":"B"}`},
		"blanks around both": {config.AccountSetting{ConfigDir: "~/.claude-b", Label: " B ", Purpose: " Clients "}, `{"configDir":"~/.claude-b","label":"B","purpose":"Clients"}`},
		"a folder as spelled": {
			config.AccountSetting{ConfigDir: "~/x/../.Claude-B/", Label: "B"},
			`{"configDir":"~/x/../.Claude-B/","label":"B"}`,
		},
		"a joined emoji and quotes": {
			config.AccountSetting{ConfigDir: "~/.claude-b", Label: familyEmoji, Purpose: `"A" \ B`},
			`{"configDir":"~/.claude-b","label":"` + familyEmoji + `","purpose":"\"A\" \\ B"}`,
		},
		"keys that adding an account doesn't set": {
			config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B", Plan: "Ultra", DailyBudgetUSD: 5},
			`{"configDir":"~/.claude-b","label":"B"}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			const before = `{"port":9000,"accounts":[{"configDir":"~/.claude"}]}`

			out, change := mustAdd(t, before, tt.account)

			assertEdit(t, before, out, change, `{"port":9000,"accounts":[{"configDir":"~/.claude"},`+tt.want+`]}`, config.AccountAdded)
		})
	}
}

// null and [] are both a list without accounts.
func TestAddAccount_ToAnEmptyList(t *testing.T) {
	for before, want := range map[string]string{
		`{"port":9000,"accounts":null}`:                 `{"port":9000,"accounts":[{"configDir":"~/.claude-c","label":"C"}]}`,
		`{"port":9000,"accounts":[]}`:                   `{"port":9000,"accounts":[{"configDir":"~/.claude-c","label":"C"}]}`,
		`{"ACCOUNTS":null,"port":9000}`:                 `{"ACCOUNTS":[{"configDir":"~/.claude-c","label":"C"}],"port":9000}`,
		"{\n\t\"accounts\": null,\n\t\"port\": 9000\n}": "{\n\t\"accounts\": [\n\t\t{\n\t\t\t\"configDir\": \"~/.claude-c\",\n\t\t\t\"label\": \"C\"\n\t\t}\n\t],\n\t\"port\": 9000\n}",
	} {
		out, change := mustAdd(t, before, config.AccountSetting{ConfigDir: "~/.claude-c", Label: "C"})

		assertEdit(t, before, out, change, want, config.AccountAdded)
	}
}

// A second list beside "Accounts" would make the user's accounts stop counting.
func TestAddAccount_EditsAKeyInTheLetterCaseItHas(t *testing.T) {
	for name, tt := range map[string]struct{ before, want string }{
		"accounts, to append": {
			`{"Accounts":[{"configDir":"~/.claude"}],"port":9000}`,
			`{"Accounts":[{"configDir":"~/.claude"},{"configDir":"~/.claude-b","label":"B","purpose":"Clients"}],"port":9000}`,
		},
		"accounts, with a letter that folds to one": {
			"{\"account\u017f\":[{\"configDir\":\"~/.claude\"}]}",
			"{\"account\u017f\":[{\"configDir\":\"~/.claude\"},{\"configDir\":\"~/.claude-b\",\"label\":\"B\",\"purpose\":\"Clients\"}]}",
		},
		"accounts, with an escape": {
			`{"\u0041ccounts":[{"configDir":"~/.claude"}]}`,
			`{"\u0041ccounts":[{"configDir":"~/.claude"},{"configDir":"~/.claude-b","label":"B","purpose":"Clients"}]}`,
		},
		"the folder": {
			`{"accounts":[{"CONFIGDIR":"~/.claude-b","label":"B"}]}`,
			`{"accounts":[{"CONFIGDIR":"~/.claude-b","label":"B","purpose":"Clients"}]}`,
		},
		"a purpose": {
			`{"accounts":[{"configDir":"~/.claude-b","Purpose":"Old","label":"B"}]}`,
			`{"accounts":[{"configDir":"~/.claude-b","Purpose":"Clients","label":"B"}]}`,
		},
		"a purpose, with an escape": {
			`{"accounts":[{"configDir":"~/.claude-b","p\u0055rpose":"Old","label":"B"}]}`,
			`{"accounts":[{"configDir":"~/.claude-b","p\u0055rpose":"Clients","label":"B"}]}`,
		},
		"a blank label": {
			`{"accounts":[{"LABEL":" ","configDir":"~/.claude-b","purpose":"Clients"}]}`,
			`{"accounts":[{"LABEL":"B","configDir":"~/.claude-b","purpose":"Clients"}]}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			out, _ := mustAdd(t, tt.before, config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B", Purpose: "Clients"})

			if out != tt.want {
				t.Errorf("AddAccount(%s)\n= %s\nwant\n  %s", tt.before, out, tt.want)
			}
		})
	}
}

// A key given twice is refused also where Load reads the file: an edit could
// change the one that doesn't count. That holds for any key of the file, and
// for an edit that would change nothing. Of two spellings, the error says which
// one counts, so that nobody deletes that one.
func TestEditAccounts_RefusesAKeyGivenTwice(t *testing.T) {
	const entry = `{"configDir":"~/.claude-b","label":"B","purpose":"Client <work> & more"}`
	const last = ": Loadline goes by the last one"
	for contents, want := range map[string]string{
		`{"port":9000,"port":9001,"accounts":[` + entry + `]}`:                                              `the top level has the key "port" more than once` + last,
		`{"accounts":[` + entry + `],"accounts":[` + entry + `]}`:                                           `the top level has the key "accounts" more than once` + last,
		`{"accounts":[{"label":"A","label":"B","configDir":"~/.claude-b"}]}`:                                `accounts[0] has the key "label" more than once` + last,
		`{"accounts":[` + entry + `,{"configDir":"~/x","plan":"a","plan":"b"}]}`:                            `accounts[1] has the key "plan" more than once` + last,
		`{"accounts":[{"configDir":"~/.claude"}],"Accounts":[` + entry + `]}`:                               `the top level has the key "accounts" more than once, as "accounts" and "Accounts"` + last,
		`{"Accounts":[` + entry + `],"accounts":[]}`:                                                        `the top level has the key "Accounts" more than once, as "Accounts" and "accounts"` + last,
		`{"accounts":[` + entry + `],"port":9000,"Accounts":[` + entry + `]}`:                               `the top level has the key "accounts" more than once, as "accounts" and "Accounts"` + last,
		`{"accounts":[` + entry + `],"projects":[],"PROJECTS":null}`:                                        `the top level has the key "projects" more than once, as "projects" and "PROJECTS"` + last,
		`{"accounts":[` + entry + `],"port":9000,"Port":9001}`:                                              `the top level has the key "port" more than once, as "port" and "Port"` + last,
		"{\"accounts\":[" + entry + "],\"account\u017f\":[" + entry + "]}":                                  "the top level has the key \"accounts\" more than once, as \"accounts\" and \"account\u017f\"" + last,
		`{"accounts":[` + entry + `],"alerts":{"weeklyPct":1,"weeklypct":2}}`:                               `alerts has the key "weeklyPct" more than once, as "weeklyPct" and "weeklypct"` + last,
		`{"accounts":[` + entry + `],"alerts":{"weeklyPct":1},"Alerts":{"contextPct":2}}`:                   `the top level has the key "alerts" more than once, as "alerts" and "Alerts": Loadline puts the two together`,
		`{"accounts":[{"configDir":"~/.claude-a","ConfigDir":"~/.claude-b"}]}`:                              `accounts[0] has the key "configDir" more than once, as "configDir" and "ConfigDir"` + last,
		`{"accounts":[{"Label":"B","label":null,"configDir":"~/.claude-b"}]}`:                               `accounts[0] has the key "Label" more than once, as "Label" and "label": Loadline passes over the one that is null`,
		`{"accounts":[{"Label":null,"label":"B","configDir":"~/.claude-b"}]}`:                               `accounts[0] has the key "Label" more than once, as "Label" and "label"` + last,
		`{"accounts":[` + entry + `,{"configDir":"~/x","purpose":"","PURPOSE":""}]}`:                        `accounts[1] has the key "purpose" more than once, as "purpose" and "PURPOSE"` + last,
		`{"accounts":[{"configDir":"~/x","credits":[{"usd":1,"USD":2,"addedAt":"2026-11-21T12:00:00Z"}]}]}`: `accounts[0].credits[0] has the key "usd" more than once, as "usd" and "USD"` + last,
		`{"accounts":[` + entry + `],"projects":[{"path":"~/x","account":"C","Account":"B"}]}`:              `projects[0] has the key "account" more than once, as "account" and "Account"` + last,
	} {
		mustLoad(t, contents)

		assertAddRefused(t, contents, accountB, jsonedit.ErrInvalid, want)
		assertRemoveRefused(t, contents, accountB.Dir(home), jsonedit.ErrInvalid, want)
		_, _, err := config.AddAccount([]byte(contents), accountB, home)
		if _, ok := errors.AsType[*jsonedit.DuplicateKeyError](err); !ok {
			t.Errorf("AddAccount(%s) = %v, want a jsonedit.DuplicateKeyError", contents, err)
		}
	}
}

// Which one counts depends on all of them, and not on the first two.
func TestEditAccounts_SaysWhichOfThreeCounts(t *testing.T) {
	const entry = `{"configDir":"~/.claude-b","label":"B"}`
	for _, tt := range []struct {
		contents, want string
		// counts reports whether Load reads what want says.
		counts func(config.Config) bool
	}{
		{
			`{"port":9000,"port":9001,"port":null,"accounts":[` + entry + `]}`,
			`the top level has the key "port" more than once: Loadline goes by the last one that is not null`,
			func(c config.Config) bool { return c.Port == 9001 },
		},
		{
			`{"accounts":[{"Label":"A","label":"B","LABEL":null,"configDir":"~/.claude-b"}]}`,
			`accounts[0] has the key "Label" more than once, as "Label", "label" and "LABEL": Loadline goes by the last one that is not null`,
			func(c config.Config) bool { return c.Accounts[0].Label == "B" },
		},
		{
			`{"accounts":[{"label":"A","label":null,"Label":"B","configDir":"~/.claude-b"}]}`,
			`accounts[0] has the key "label" more than once, as "label" and "Label": Loadline goes by the last one`,
			func(c config.Config) bool { return c.Accounts[0].Label == "B" },
		},
		{
			`{"accounts":[{"label":"B","label":null,"label":null,"configDir":"~/.claude-b"}]}`,
			`accounts[0] has the key "label" more than once: Loadline goes by the last one that is not null`,
			func(c config.Config) bool { return c.Accounts[0].Label == "B" },
		},
		{
			`{"projects":[{"path":"~/x","account":"B"}],"projects":null,"projects":null,"accounts":[` + entry + `]}`,
			`the top level has the key "projects" more than once: Loadline goes by the last one`,
			func(c config.Config) bool { return len(c.Projects) == 0 },
		},
		{
			`{"alerts":{"weeklyPct":1},"alerts":{"contextPct":2},"alerts":null,"accounts":[` + entry + `]}`,
			`the top level has the key "alerts" more than once: Loadline puts together those that are not null`,
			func(c config.Config) bool { return c.Alerts.WeeklyPct == 1 && c.Alerts.ContextPct == 2 },
		},
		{
			`{"alerts":{"weeklyPct":1},"alerts":{"contextPct":2},"alerts":{"weeklyPct":3},"accounts":[` + entry + `]}`,
			`the top level has the key "alerts" more than once: Loadline puts them together`,
			func(c config.Config) bool { return c.Alerts.WeeklyPct == 3 && c.Alerts.ContextPct == 2 },
		},
		{
			`{"alerts":{"weeklyPct":1},"alerts":null,"accounts":[` + entry + `]}`,
			`the top level has the key "alerts" more than once: Loadline passes over the one that is null`,
			func(c config.Config) bool { return c.Alerts.WeeklyPct == 1 },
		},
	} {
		if cfg := mustLoad(t, tt.contents); !tt.counts(cfg) {
			t.Errorf("Load(%s) = %+v, which is not what the error says", tt.contents, cfg)
		}
		assertAddRefused(t, tt.contents, accountB, jsonedit.ErrInvalid, tt.want)
	}
}

// The reason is the one Load gives, and an edit doesn't hide it. A file that
// is there and empty isn't a missing one.
func TestEditAccounts_RefusesAFileThatLoadRefuses(t *testing.T) {
	for _, contents := range []string{
		``, " \n", `[]`, `{"port":80}`, `{"port":9000,}`, `{"port":9000} {}`, `{"unknown":1}`,
		"{\n  // the port\n  \"port\": 9000\n}",
		`{"accounts":[{"label":"B"}]}`,
		`{"accounts":[{"configDir":"~/.claude-b","label":"B","lable":"B"}]}`,
		`{"accounts":[{"configDir":"~/.claude-b","label":"B"}],"projects":[{"path":"~/work","account":"C"}]}`,
		`{"port":80,"port":9000,"accounts":[{"configDir":"relative"}]}`,
	} {
		path := writeConfig(t, contents)
		_, loadErr := config.Load(path, home)
		if loadErr == nil {
			t.Fatalf("Load accepts %q", contents)
		}
		want := strings.TrimPrefix(loadErr.Error(), "invalid config "+path+": ")

		assertAddRefused(t, contents, accountB, nil, want)
		assertRemoveRefused(t, contents, accountB.Dir(home), nil, want)
	}
}

// Load reads null as a config without a key, but there is no object to put one in.
func TestEditAccounts_RefusesAFileWithoutAnObject(t *testing.T) {
	mustLoad(t, `null`)

	assertAddRefused(t, `null`, accountB, jsonedit.ErrInvalid, "it must hold a JSON object")
}

func TestAddAccount_RefusesAnInvalidResult(t *testing.T) {
	const contents = `{"accounts":[{"configDir":"~/.claude","label":"Main"}]}`
	for name, tt := range map[string]struct {
		account config.AccountSetting
		want    string
	}{
		"no folder":          {config.AccountSetting{Label: "B"}, "configDir must not be empty"},
		"a relative folder":  {config.AccountSetting{ConfigDir: "claude-b", Label: "B"}, `configDir "claude-b" must be an absolute path or start with ~/`},
		"no label":           {config.AccountSetting{ConfigDir: "~/.claude-b"}, "label must not be empty"},
		"a blank label":      {config.AccountSetting{ConfigDir: "~/.claude-b", Label: " \t"}, "label must not be empty"},
		"an invisible label": {config.AccountSetting{ConfigDir: "~/.claude-b", Label: "\u200d"}, "label must not be empty"},
		"a long label": {
			config.AccountSetting{ConfigDir: "~/.claude-b", Label: strings.Repeat("x", 33)},
			"label is 33 characters, more than 32",
		},
		"a line break in the purpose": {
			config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B", Purpose: "a\nb"},
			"purpose holds the invisible character U+000A",
		},
	} {
		t.Run(name, func(t *testing.T) {
			assertAddRefused(t, contents, tt.account, nil, tt.want)
		})
	}
}

// JSON holds no other text. An entry with a replacement character in its folder
// would name another folder.
func TestAddAccount_RefusesTextThatIsNotUTF8(t *testing.T) {
	for want, account := range map[string]config.AccountSetting{
		`configDir "~/.claude-B\xfcro" is not valid UTF-8`: {ConfigDir: "~/.claude-B\xfcro", Label: "B"},
		`label "B\xfcro" is not valid UTF-8`:               {ConfigDir: "~/.claude-b", Label: "B\xfcro"},
		`purpose "B\xfcro" is not valid UTF-8`:             {ConfigDir: "~/.claude-b", Label: "B", Purpose: " B\xfcro "},
	} {
		assertAddRefused(t, `{"accounts":[{"configDir":"~/.claude-b"}]}`, account, nil, want)
	}
}

func TestAddAccount_RefusesATakenLabel(t *testing.T) {
	const labels = `{"accounts":[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-work","label":" Wo\u200drk "},{"configDir":"~/.claude-c"}]}`
	const taken = `"%s" names another account: accounts[1] "~/.claude-work"`
	for _, label := range []string{"Work", "wORK", " Work\t", "W\u200cork"} {
		want := fmt.Sprintf(taken, strings.TrimSpace(label))
		t.Run("for a new account "+label, func(t *testing.T) {
			assertAddRefused(t, labels, config.AccountSetting{ConfigDir: "~/.claude-b", Label: label}, config.ErrLabelTaken, want)
		})
		t.Run("for an account without one "+label, func(t *testing.T) {
			assertAddRefused(t, labels, config.AccountSetting{ConfigDir: "~/.claude-c", Label: label}, config.ErrLabelTaken, want)
		})
	}
	t.Run("that two accounts share", func(t *testing.T) {
		assertAddRefused(t, `{`+fiveAccounts+`}`, config.AccountSetting{ConfigDir: "~/.claude-b", Label: "TWIN"}, config.ErrLabelTaken,
			`"TWIN" names another account: accounts[2] "~/.claude-c", accounts[3] "~/.claude-d"`)
	})
}

func TestAddAccount_RefusesADifferentLabelOnAnExistingEntry(t *testing.T) {
	const contents = `{"accounts":[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-b","label":"B\u200dX","purpose":"Clients"}]}`
	const which = " is not the account's label, which is \"B\u200dX\": accounts[1] \"~/.claude-b\""
	for _, label := range []string{"Work", "C\u200dX", "Main"} { // Main is another account's label too
		assertAddRefused(t, contents, config.AccountSetting{ConfigDir: "~/.claude-b", Label: label}, config.ErrLabelDiffers, `"`+label+`"`+which)
	}
}

func TestAddAccount_SetsThePurposeOfAnExistingEntry(t *testing.T) {
	folder := abs(".claude-b")
	entry := func(purpose string) string {
		return `{"accounts":[{"configDir":"~/.claude"},{"label": "B" ,"configDir":` + q(t, folder) + purpose +
			`, "plan":"Ultra", "credits":[ {"usd":2e1,"addedAt":"2026-11-21T12:00:00-08:00"} ],"dailyBudgetUSD":5.50}],"port":9000}`
	}
	want := entry(`,"purpose":"Client <work> & more"`)
	for name, before := range map[string]string{
		"another purpose": entry(`,"purpose":"Old \u0041"`),
		"another case":    entry(`,"purpose":"client <work> & More"`),
		"a blank purpose": entry(`,"purpose":""`),
		"null":            entry(`,"purpose":null`),
	} {
		t.Run(name, func(t *testing.T) {
			out, change := mustAdd(t, before, accountB)

			assertEdit(t, before, out, change, want, config.AccountUpdated)
		})
	}
	t.Run("no purpose", func(t *testing.T) {
		before := entry("")
		out, change := mustAdd(t, before, accountB)

		want := strings.Replace(before, `"dailyBudgetUSD":5.50}`, `"dailyBudgetUSD":5.50,"purpose":"Client <work> & more"}`, 1)
		assertEdit(t, before, out, change, want, config.AccountUpdated)
	})
	t.Run("on lines of their own", func(t *testing.T) {
		const before = "{\r\n    \"accounts\": [\r\n        {\r\n            \"configDir\": \"~/.claude-b\"\r\n        }\r\n    ]\r\n}"
		out, change := mustAdd(t, before, accountB)

		want := strings.Replace(before, `"~/.claude-b"`,
			"\"~/.claude-b\",\r\n            \"label\": \"B\",\r\n            \"purpose\": \"Client <work> & more\"", 1)
		assertEdit(t, before, out, change, want, config.AccountUpdated)
	})
}

// Without a label, neither projects nor LOADLINE_ACCOUNT can name the account.
func TestAddAccount_LabelsAnEntryWithoutOne(t *testing.T) {
	for before, want := range map[string]string{
		`{"accounts":[{"configDir":"~/.claude-b","plan":"Ultra"}]}`:      `{"accounts":[{"configDir":"~/.claude-b","plan":"Ultra","label":"B"}]}`,
		`{"accounts":[{"label":"","configDir":"~/.claude-b"}]}`:          `{"accounts":[{"label":"B","configDir":"~/.claude-b"}]}`,
		`{"accounts":[{"label":null,"configDir":"~/.claude-b"}]}`:        `{"accounts":[{"label":"B","configDir":"~/.claude-b"}]}`,
		`{"accounts":[{"label":"\u200d","configDir":"~/.claude-b"}]}`:    `{"accounts":[{"label":"B","configDir":"~/.claude-b"}]}`,
		`{"accounts":[{"configDir":"~/.claude-b","purpose":"Clients"}]}`: `{"accounts":[{"configDir":"~/.claude-b","purpose":"Clients","label":"B"}]}`,
	} {
		out, change := mustAdd(t, before, config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B"})

		assertEdit(t, before, out, change, want, config.AccountUpdated)
	}
}

// The bytes come back as they are when there is nothing to change, and no
// purpose in the call leaves the one that is there.
func TestAddAccount_Idempotent(t *testing.T) {
	const contents = "{ \"accounts\" : [ {\"purpose\": \"Clients\",\"label\":\"Bu\u0072o\",\"configDir\":\"~/.claude-b\" } ] }\r\n"
	for name, account := range map[string]config.AccountSetting{
		"the same account":                 {ConfigDir: "~/.claude-b", Label: "Buro", Purpose: "Clients"},
		"no purpose":                       {ConfigDir: "~/.claude-b", Label: "Buro"},
		"a blank purpose":                  {ConfigDir: "~/.claude-b", Label: "Buro", Purpose: "  "},
		"blanks and another case":          {ConfigDir: "~/.claude-b", Label: " bURO ", Purpose: " Clients "},
		"a joiner in the label":            {ConfigDir: "~/.claude-b", Label: "Bu\u200dro", Purpose: "Clients"},
		"another spelling of the folder":   {ConfigDir: abs("x/../.claude-b/"), Label: "Buro", Purpose: "Clients"},
		"a plan, which adding doesn't set": {ConfigDir: "~/.claude-b", Label: "Buro", Plan: "Ultra"},
	} {
		t.Run(name, func(t *testing.T) {
			out, change := mustAdd(t, contents, account)

			assertEdit(t, contents, out, change, contents, config.AccountUnchanged)
		})
	}
	t.Run("a second time", func(t *testing.T) {
		once, _ := mustAdd(t, `{"port":9000}`, accountB)

		twice, change := mustAdd(t, once, accountB)

		assertEdit(t, once, twice, change, once, config.AccountUnchanged)
	})
}

func TestRemoveAccount_RoundTrip(t *testing.T) {
	for _, before := range []string{
		`{}`, "{}\n", `{"port":9000}`, "{\"port\": 9000, \"appWindow\": false}\r\n",
		"\xef\xbb\xbf{\r\n\t\"port\": 9000\r\n}\r\n",
		"{\n  \"port\": 9000 }", "{\n  \"accounts\": [\n    {\"configDir\": \"~/.claude\"} ] }",
		`{"accounts":[{"configDir":"~/.claude"}]}`,
		`{"Accounts" : [ {"configDir":"~/.claude"} ] , "port" : 9000 }`,
		"{\n  \"accounts\": [{\n    \"configDir\": \"~/.claude\"\n  }]\n}\n",
		"{\n  \"accounts\": [\n    {\"configDir\": \"~/.claude\"}, {\"configDir\": \"~/.claude-c\"}\n  ]\n}",
	} {
		added, change := mustAdd(t, before, accountB)
		if change != config.AccountAdded || added == before {
			t.Errorf("AddAccount(%q) = change %d, %q; want it added", before, change, added)
		}

		if got := mustRemove(t, added, "~/.claude-b"); got != before {
			t.Errorf("adding to and removing from\n%q gives\n%q by way of\n%q", before, got, added)
		}
	}
}

func TestRemoveAccount_TakesTheEntryWithEverythingInIt(t *testing.T) {
	const (
		first  = `{ "configDir": "~/.claude-a", "label": "A" }`
		middle = `{ "label": "B", "configDir": "~/.claude-b", "credits": [ { "usd": 5, "addedAt": "2026-11-21T12:00:00Z" } ], "plan": "Ultra" }`
		last   = `{ "configDir": "~/.claude-c", "label": "C" }`
		all    = `{ "port": 9000, "Accounts": [ ` + first + `, ` + middle + `, ` + last + ` ], "projects": [ { "path": "~/work", "account": "c" } ] }`
	)
	for name, tt := range map[string]struct{ before, dir, want string }{
		"the first":  {all, "~/.claude-a", strings.Replace(all, first+", ", "", 1)},
		"the middle": {all, "~/.claude-b", strings.Replace(all, middle+", ", "", 1)},
		"the last, and the key with it": {
			`{ "port": 9000, "Accounts": [ ` + middle + ` ], "appWindow": false }`, "~/.claude-b", `{ "port": 9000, "appWindow": false }`,
		},
		"the last, and nothing else is there": {`{"accounts":[{"configDir":"~/.claude-b"}]}`, "~/.claude-b", `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			if got := mustRemove(t, tt.before, tt.dir); got != tt.want {
				t.Errorf("RemoveAccount(%s, %s)\n= %s\nwant\n  %s", tt.before, tt.dir, got, tt.want)
			}
		})
	}
}

func TestRemoveAccount_ThatIsNotListed(t *testing.T) {
	for _, contents := range [][]byte{nil, []byte(`{}`), []byte("{ \"accounts\": null }\n"), []byte(`{"accounts":[ ]}`), []byte(`{` + fiveAccounts + `}`)} {
		out, removed, err := config.RemoveAccount(contents, dirOf("~/.claude-b"), home)

		if err != nil || removed || !bytes.Equal(out, contents) || (out == nil) != (contents == nil) {
			t.Errorf("RemoveAccount(%q) = %q, %t, %v; want the bytes given and nothing removed", contents, out, removed, err)
		}
	}
}

func TestRemoveAccount_RefusesWhileProjectsNameIt(t *testing.T) {
	contents := withProjects(project(t, "~/work", " wORK "), project(t, "~/notes", "Main"), project(t, "~/clients/**", "Wo\u200drk"))

	assertRemoveRefused(t, contents, dirOf("~/.claude-work"), config.ErrAccountInUse,
		`"Work" is in use by projects[0] "~/work", projects[2] "~/clients/**": accounts[1] "~/.claude-work"`)
	if got := mustRemove(t, contents, "~/.claude-e"); strings.Contains(got, ".claude-e") {
		t.Errorf("RemoveAccount left the account without projects: %s", got)
	}
}

// The check knows the config that has to come out, whatever goes wrong on the
// way there.
func TestCheckEdit(t *testing.T) {
	const entries = `{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-c","label":"C","credits":[{"usd":5,"addedAt":"2026-11-21T12:00:00-08:00"}]}`
	const work = `"projects":[{"path":"~/work","account":"C"}]`
	const added = `{"configDir":"~/.claude-b","label":"B"}`
	want := mustLoad(t, `{"port":9000,"accounts":[`+entries+`],`+work+`}`)
	want.Accounts = append(slices.Clone(want.Accounts), config.AccountSetting{ConfigDir: "~/.claude-b", Label: "B"})

	for _, right := range []string{
		`{"port":9000,"accounts":[` + entries + `,` + added + `],` + work + `}`,
		"\xef\xbb\xbf{" + work + `, "ACCOUNTS" : [` + entries + `,` + added + `], "port":9000}`,
	} {
		if err := config.CheckEdit([]byte(right), want, home); err != nil {
			t.Errorf("CheckEdit(%s) = %v, want no error", right, err)
		}
	}
	const other = "the edited config would not read back as intended"
	for name, tt := range map[string]struct{ out, want string }{
		"the account isn't there": {`{"port":9000,"accounts":[` + entries + `],` + work + `}`, other},
		"the account is there with another label": {
			`{"port":9000,"accounts":[` + entries + `,{"configDir":"~/.claude-b","label":"b"}],` + work + `}`, other,
		},
		"another place in the list": {`{"port":9000,"accounts":[` + added + `,` + entries + `],` + work + `}`, other},
		"a grant is gone": {
			`{"port":9000,"accounts":[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-c","label":"C"},` + added + `],` + work + `}`, other,
		},
		"another setting below the top": {
			`{"port":9000,"alerts":{"weeklyPct":75},"accounts":[` + entries + `,` + added + `],` + work + `}`, other,
		},
		"a setting is gone": {`{"accounts":[` + entries + `,` + added + `],` + work + `}`, other},
		"the projects are":  {`{"port":9000,"accounts":[` + entries + `,` + added + `]}`, other},
		"the list that doesn't count was edited": {
			`{"port":9000,"accounts":[` + entries + `,` + added + `],"Accounts":[` + entries + `],` + work + `}`, other,
		},
		"a second list hides the first": {
			`{"port":9000,"Accounts":[` + entries + `],"accounts":[` + added + `]}`, other,
		},
		"a file that Load refuses": {
			`{"port":9000,"Accounts":[` + entries + `],"accounts":[` + added + `],` + work + `}`,
			`the edited config would not load: projects[0].account "C" names no account; the accounts with labels are "B"; ` +
				`to name the default account, add {"configDir": "~/.claude", "label": "Main"} to accounts`,
		},
		"no JSON": {`{"port":9000`, "the edited config would not load: unexpected EOF"},
	} {
		if err := config.CheckEdit([]byte(tt.out), want, home); err == nil || err.Error() != tt.want {
			t.Errorf("%s: CheckEdit(%s): error\n%v\nwant\n%s", name, tt.out, err, tt.want)
		}
	}
}

// Both edits end with the check, though no edit is known that fails it.
func TestFinishEdit(t *testing.T) {
	const contents = "\xef\xbb\xbf{ \"port\": 9000 }\r\n"
	want := mustLoad(t, contents)

	out, err := config.FinishEdit(t, []byte(contents), want, home)
	if err != nil || string(out) != contents {
		t.Errorf("FinishEdit = %q, %v; want the document's bytes", out, err)
	}

	want.Port = 9001
	out, err = config.FinishEdit(t, []byte(contents), want, home)
	if err == nil || err.Error() != "the edited config would not read back as intended" || out != nil {
		t.Errorf("FinishEdit = %q, %v; want the check's error alone", out, err)
	}
}
