package accountcmd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/accountcmd"
	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathkey"
)

const (
	closeSessionsLine = "Close every Claude Code session of this account first: one that is running can write over what Loadline changes here.\n"
	signInsLine       = "Loadline copies no sign-ins: if a server asks for one, run /mcp in this account.\n"
	configReadLine    = "loadline start reads config.json each time; the dashboard picks up the change when its server next starts.\n"
)

// newAccountSteps are the lines that say what a new account b gets, but for its
// config entry and its MCP servers.
func (f *accountsFixture) newAccountSteps() string {
	f.t.Helper()
	layout := f.layout()
	lines := "  created  " + layout.Folder + "\n"
	for _, name := range append(slices.Clone(accountsetup.SharedDirs), "history.jsonl") {
		lines += "  linked   " + name + "\n"
	}
	lines += "  created  CLAUDE.md (imports ~/.claude/CLAUDE.md)\n"
	for _, launcher := range accountsetup.Launchers(layout) {
		lines += "  created  " + launcher.Path + "\n"
	}
	return lines
}

func (f *accountsFixture) configAdded() string {
	return "  config   \"B\" added to " + f.configFile() + "\n"
}

const (
	mcpSteps = "  mcp      dock\n  mcp      harbor\n"

	// oneServerLine and twoServersLine come before claude adds servers.
	oneServerLine  = "Adding 1 MCP server with claude, which can take up to 30 seconds.\n"
	twoServersLine = "Adding 2 MCP servers with claude, which can take up to 30 seconds for each.\n"
)

// wantMainKept checks that all that the main account had before is still there
// as it was. More can have come.
func (f *accountsFixture) wantMainKept(before map[string]string) {
	f.t.Helper()
	now := f.tree()
	for name, was := range before {
		if (name == "home/.claude.json" || strings.HasPrefix(name, "home/.claude/")) && now[name] != was {
			f.t.Errorf("%s was %q and is %q", name, was, now[name])
		}
	}
}

// wantShared checks that the account b shares everything.
func (f *accountsFixture) wantShared() {
	f.t.Helper()
	layout := f.layout()
	if got := accountsetup.Classify(f.home, layout.Folder, accountsetup.OSFS{}); got != accountsetup.SharingShared {
		f.t.Errorf("Classify(%s) = %d; want that it shares everything", layout.Folder, got)
	}
}

func TestAccountsAdd_SetsUpAnAccountThatSharesTheMainOne(t *testing.T) {
	f := newAccountsFixture(t)
	before := f.tree()
	folder := f.path(".claude-b")

	got := f.run("", "add", "b", "--purpose", "Client work", "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("add = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	mustEqual(t, "stdout", got.stdout, "Planned for account \"B\" (Client work), nothing is changed yet:\n"+
		f.newAccountSteps()+f.configAdded()+mcpSteps+
		twoServersLine+"This account has the MCP servers dock, harbor now.\n"+signInsLine+
		"ready    "+folder+". Next: run 'claude-b' and sign in with this account's email.\n"+configReadLine)

	f.wantMainKept(before)
	f.wantShared()
	for name, want := range map[string]string{
		".claude-b/skills/x.md": "a skill", ".claude-b/rules/tide.md": "a rule", ".claude-b/projects/harbor-api/session.jsonl": "a transcript",
	} {
		if got := f.read(name); got != want {
			t.Errorf("%s holds %q; want %q", name, got, want)
		}
	}
	if same, err := fslink.SameFile(f.path(".claude/history.jsonl"), f.path(".claude-b/history.jsonl")); err != nil || !same {
		t.Errorf("the two histories are one file: %v, %v; want true", same, err)
	}
	for _, launcher := range accountsetup.Launchers(f.layout()) {
		if content, err := os.ReadFile(launcher.Path); err != nil || string(content) != string(launcher.Content) {
			t.Errorf("%s holds %q, %v; want\n%s", launcher.Path, content, err, launcher.Content)
		}
	}
	cfg := f.config()
	if len(cfg.Accounts) != 2 || cfg.Accounts[1].ConfigDir != "~/.claude-b" || cfg.Accounts[1].Label != "B" || cfg.Accounts[1].Purpose != "Client work" {
		t.Errorf("the accounts are %+v; want Main and B", cfg.Accounts)
	}
	f.wantServersAdded("dock", "harbor")
	for name, is := range f.tree() {
		if strings.Contains(is, secretText) && name != "home/.claude.json" && name != "home/.claude-b/.claude.json" {
			t.Errorf("a secret is in %s", name)
		}
	}
}

// wantServersAdded checks that claude was asked to add each of the servers names
// to the account b, in this order, and that no secret was where another program
// can see it.
func (f *accountsFixture) wantServersAdded(names ...string) {
	f.t.Helper()
	main := gjson.Get(f.read(".claude.json"), "mcpServers")
	calls := f.mcpCalls()
	if len(calls) != len(names) {
		f.t.Fatalf("claude ran %d times; want %d", len(calls), len(names))
	}
	for i, call := range calls {
		if want := []string{"mcp", "add-json", "--scope", "user", names[i], "-"}; !slices.Equal(call.Args, want) {
			f.t.Errorf("claude ran with %q; want %q", call.Args, want)
		}
		if pathkey.Key(call.ConfigDir) != pathkey.Key(f.path(".claude-b")) {
			f.t.Errorf("claude ran for %s; want the account's folder", call.ConfigDir)
		}
		if want := gjson.Get(main.Raw, names[i]+"|@ugly").Raw; call.Stdin != want {
			f.t.Errorf("claude read\n%s\nwant\n%s", call.Stdin, want)
		}
		if strings.Contains(strings.Join(append(call.Args, call.Env...), "\n"), secretText) {
			f.t.Errorf("a secret is in the arguments or the environment of claude %q", call.Args)
		}
	}
}

func TestAccountsAdd_DryRunListsTheMCPServersAndWritesNothing(t *testing.T) {
	f := newAccountsFixture(t)
	before := f.tree()

	got := f.run("", "add", "b", "--purpose", "Client work", "--dry-run")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("add = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	mustEqual(t, "stdout", got.stdout, "Planned for account \"B\" (Client work), nothing is changed yet:\n"+
		f.newAccountSteps()+f.configAdded()+mcpSteps+"Dry run: nothing was written.\n")
	f.wantTree(before)
	if calls := f.mcpCalls(); len(calls) > 0 {
		t.Errorf("claude ran: %+v", calls)
	}
}

func TestAccountsAdd_AsksFirst(t *testing.T) {
	f := newAccountsFixture(t)
	before := f.tree()
	for _, answer := range []string{"n\n", "\n", "", "yess\n", "no y\n"} {
		got := f.run(answer, "add", "b", "--purpose", "x")
		if got.code != 1 || got.stderr != "" {
			t.Errorf("%q: add = %d, stderr %q; want 1 and none", answer, got.code, got.stderr)
		}
		wantHas(t, "stdout", got.stdout, mcpSteps+"Apply these changes? [y/N] ", "Nothing was changed.\n")
		f.wantTree(before)
	}

	if got := f.run("y\n", "add", "b", "--purpose", "x"); got.code != 0 || got.stderr != "" {
		t.Errorf("add = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	f.wantShared()
}

// A question nobody could read is not asked, and a Ctrl+C at the prompt, which
// still takes an answer, counts.
func TestAccountsAdd_TakesNoAnswerThatIsNone(t *testing.T) {
	f := newAccountsFixture(t)
	before := f.tree()

	// With --yes there is no question, but nobody has seen the steps either.
	for _, flags := range [][]string{nil, {"--yes"}} {
		var stderr strings.Builder
		args := append([]string{"accounts", "add", "b", "--purpose", "x"}, flags...)
		code := cli.Run(t.Context(), args, console.IO{In: strings.NewReader("y\n"), Out: failingWriter{}, Err: &stderr}, sealedPlatform)
		if code != 1 || !strings.Contains(stderr.String(), "write output: ") {
			t.Errorf("without an output, add %q = %d, stderr %q; want 1 and why", flags, code, stderr.String())
		}
		f.wantTree(before)
	}

	ctx, cancel := context.WithCancel(t.Context())
	got := f.runIn(ctx, readerFunc(func(p []byte) (int, error) { cancel(); return copy(p, "y\n"), io.EOF }), "add", "b", "--purpose", "x")
	if got.code != 1 || got.stderr != "loadline: interrupted; nothing was changed, so run the command again\n" {
		t.Errorf("interrupted, add = %d, stderr %q; want 1 and that nothing was changed", got.code, got.stderr)
	}
	f.wantTree(before)
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestAccountsAdd_TwiceChangesNothing(t *testing.T) {
	f := newAccountsFixture(t)
	f.mustRun("add", "b", "--purpose", "Client work")
	before, calls := f.tree(), len(f.mcpCalls())

	for _, args := range [][]string{{"add", "b"}, {"add", "b", "--purpose", "Client work", "--label", "b"}, {"add", "b", "--yes"}, {"add", "b", "--dry-run"}} {
		got := f.run("", args...)
		if got.code != 0 || got.stderr != "" {
			t.Errorf("accounts %q = %d, stderr %q; want 0 and none", args, got.code, got.stderr)
		}
		mustEqual(t, "stdout", got.stdout, "Nothing left to do for account \"B\" in "+f.path(".claude-b")+".\n")
	}

	f.wantTree(before)
	if got := len(f.mcpCalls()); got != calls {
		t.Errorf("claude ran %d times more; want none", got-calls)
	}
}

func TestAccountsAdd_RepairsWhatIsMissing(t *testing.T) {
	f := newAccountsFixture(t)
	f.mustRun("add", "b", "--purpose", "Client work")
	launcher := accountsetup.Launchers(f.layout())[0].Path
	whole := f.tree()
	f.remove(".claude-b/skills")
	if err := os.Remove(launcher); err != nil {
		t.Fatal(err)
	}

	got := f.run("", "add", "b", "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("add = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	mustEqual(t, "stdout", got.stdout, "Planned for account \"B\" (Client work), nothing is changed yet:\n"+
		"  linked   skills\n  created  "+launcher+"\n"+closeSessionsLine+
		"ready    "+f.path(".claude-b")+". To use it, run 'claude-b'. If it has no sign-in yet, sign in there with this account's email.\n")
	f.wantTree(whole)
}

// A session of the account writes in the account's folder and nowhere else.
func TestAccountsAdd_AsksToCloseTheSessionsWhenItChangesTheFolder(t *testing.T) {
	f := newAccountsFixture(t)
	f.mustRun("add", "b", "--purpose", "x")
	if err := os.Remove(accountsetup.Launchers(f.layout())[0].Path); err != nil {
		t.Fatal(err)
	}
	got := f.mustRun("add", "b", "--dry-run")
	wantHas(t, "stdout for a launcher", got.stdout, "  created  ")
	wantLacks(t, "stdout for a launcher", got.stdout, closeSessionsLine)

	f.mustRun("add", "b")
	f.write(".claude-b/.claude.json", "{}")
	got = f.mustRun("add", "b", "--dry-run")
	wantHas(t, "stdout for two servers", got.stdout, mcpSteps+closeSessionsLine)
}

func TestAccountsAdd_RefusesWhatItDidNotMake(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude-b/skills/mine.md", "mine")
	f.write(".claude-b/agents", "mine")
	before := f.tree()

	for _, args := range [][]string{{"--yes"}, {"--dry-run"}, nil} {
		got := f.run("y\n", append([]string{"add", "b", "--purpose", "x"}, args...)...)
		if got.code != 1 {
			t.Errorf("add %q = %d; want 1", args, got.code)
		}
		mustEqual(t, "stdout", got.stdout, "Nothing was changed.\n")
		mustEqual(t, "stderr", got.stderr, ""+
			"loadline: "+f.path(".claude-b/skills")+" already exists and is not a link to "+f.path(".claude/skills")+
			": it is a folder that holds mine.md. Move it aside and re-run.\n"+
			"loadline: "+f.path(".claude-b/agents")+" already exists and is not a link to "+f.path(".claude/agents")+". Move it aside and re-run.\n")
		f.wantTree(before)
	}
}

// Whatever a name on the disk or in the config holds, the terminal shows a text.
func TestAccountsAdd_ShowsNamesAsText(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude-b/skills/mine\u202ecod.md", "mine")
	got := f.run("", "add", "b", "--purpose", "x")
	wantHas(t, "stderr", got.stderr, "a folder that holds minecod.md. ")
}

// People have set such accounts up by hand, with junctions or symbolic links and
// launchers of an older form. One like that is taken as it is.
func TestAccountsAdd_AdoptsTheReferenceSetup(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude-b/settings.json", `{"model":"opus"}`)
	f.write(".claude-b/CLAUDE.md", "@~/.claude/CLAUDE.md\r\n")
	f.write(".claude-b/.credentials.json", "account b's sign-in")
	for _, name := range accountsetup.SharedDirs {
		fspermtest.LinkFolder(t, f.path(".claude-b/"+name), f.path(".claude/"+name))
	}
	if err := os.Link(f.path(".claude/history.jsonl"), f.path(".claude-b/history.jsonl")); err != nil {
		t.Fatal(err)
	}
	for _, launcher := range accountsetup.Launchers(f.layout()) {
		content := launcher.Content
		if runtime.GOOS == "windows" {
			var err error
			if content, err = os.ReadFile(filepath.Join("..", "accountsetup", "testdata", "launchers", "reference-shaped", filepath.Base(launcher.Path))); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(f.bin(), filepath.Base(launcher.Path)), content, 0o700); err != nil { //nolint:gosec // G703: a file of the test's own
			t.Fatal(err)
		}
	}
	f.configure(fmt.Sprintf(`{"accounts": [{"configDir": "~/.claude", "label": "Main"}, {"configDir": %q, "label": "B", "dailyBudgetUSD": 5}]}`, f.path(".claude-b")))
	before := f.tree()

	got := f.run("", "add", "b", "--purpose", "Client work", "--no-mcp", "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("add = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	mustEqual(t, "stdout", got.stdout, "Planned for account \"B\" (Client work), nothing is changed yet:\n"+
		"  config   \"B\" changed in "+f.configFile()+"\n"+
		"ready    "+f.path(".claude-b")+". To use it, run 'claude-b'. If it has no sign-in yet, sign in there with this account's email.\n"+configReadLine)
	cfg := f.config()
	if len(cfg.Accounts) != 2 || cfg.Accounts[1].Purpose != "Client work" || cfg.Accounts[1].DailyBudgetUSD != 5 || cfg.Accounts[1].ConfigDir != f.path(".claude-b") {
		t.Errorf("the accounts are %+v; want B as it was, with a purpose", cfg.Accounts)
	}
	after := f.tree()
	for _, tree := range []map[string]string{before, after} {
		maps.DeleteFunc(tree, func(name, _ string) bool { return strings.HasPrefix(name, "loadline/config.json") })
	}
	if !maps.Equal(after, before) {
		t.Errorf("the disk holds\n%v\nwant\n%v", after, before)
	}
}

// Nothing of Loadline's needs to be there before the first account is added.
func TestAccountsAdd_MakesTheFirstConfig(t *testing.T) {
	for name, inDataDir := range map[string]bool{"in the data directory": true, "apart from it": false} {
		t.Run(name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.loadlineHome = filepath.Join(f.home, "new", "loadline")
			t.Setenv("LOADLINE_HOME", f.loadlineHome)
			if !inDataDir {
				f.lookForConfigIn(f.path("new/settings"))
			}

			got := f.run("", "add", "b", "--purpose", "Client work", "--yes")

			if got.code != 0 || got.stderr != "" {
				t.Errorf("add = %d, stderr %q; want 0 and none", got.code, got.stderr)
			}
			content, err := os.ReadFile(f.configFile())
			if err != nil {
				t.Fatal(err)
			}
			if got := gjson.GetBytes(content, "accounts.0.purpose").String(); got != "Client work" {
				t.Errorf("the config is %s; want the account in it", content)
			}
			if _, err := os.Stat(f.loadlineHome); (err == nil) != inDataDir {
				t.Errorf("looking at the data directory gives %v; want it made: %t", err, inDataDir)
			}
		})
	}
}

func TestAccountsAdd_WarnsAboutSharedCredentials(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude/settings.json", `{"env": {"ANTHROPIC_API_KEY": "s3cret-key"}}`)

	got := f.run("", "add", "b", "--purpose", "x", "--yes")

	if got.code != 0 {
		t.Errorf("add = %d; want 0", got.code)
	}
	mustEqual(t, "stderr", got.stderr, "loadline: warning: "+f.path(".claude/settings.json")+" sets ANTHROPIC_API_KEY. "+
		"Every account that gets these settings uses that, and no sign-in of its own. To keep the accounts apart, give it to one account only.\n")
}

func TestAccountsAdd_RequiresAPurpose(t *testing.T) {
	f := newAccountsFixture(t)
	f.configure(`{"accounts": [{"configDir": "~/.claude-c", "label": "C"}]}`)
	before := f.tree()
	for _, args := range [][]string{{"add", "b"}, {"add", "b", "--yes"}, {"add", "c"}, {"add", "b", "--dry-run"}} {
		got := f.run("y\n", args...)
		if got.code != 2 || got.stdout != "" || !strings.HasPrefix(got.stderr, "loadline accounts add: --purpose is required: say what this account is for\n") {
			t.Errorf("accounts %q = %d, stdout %q, stderr %q; want 2 and that a purpose is missing", args, got.code, got.stdout, got.stderr)
		}
	}
	f.wantTree(before)
}

// An empty one is a slip, also where the config has another.
func TestAccountsAdd_RefusesABlankPurposeOrLabel(t *testing.T) {
	f := newAccountsFixture(t)
	f.configure(`{"accounts": [{"configDir": "~/.claude-b", "label": "B", "purpose": "Client work"}]}`)
	before := f.tree()
	for _, flag := range []string{"purpose", "label"} {
		for _, blank := range []string{"", "  "} {
			for _, name := range []string{"b", "c"} {
				got := f.run("y\n", "add", name, "--"+flag, blank, "--yes")
				if got.code != 2 || got.stdout != "" || !strings.HasPrefix(got.stderr, "loadline accounts add: --"+flag+" must not be empty\n") {
					t.Errorf("add %s --%s %q = %d, stdout %q, stderr %q; want 2, and that it must not be empty", name, flag, blank, got.code, got.stdout, got.stderr)
				}
			}
		}
	}
	f.wantTree(before)
}

func TestAccountsAdd_Labels(t *testing.T) {
	for _, tt := range []struct {
		name, config string
		args         []string
		// label is what the account has in the end, or refused is why there is
		// none.
		label, refused string
	}{
		{"from the name", `{}`, nil, "B", ""},
		{"as given", `{}`, []string{"--label", "Client B"}, "Client B", ""},
		{"the config's own", `{"accounts": [{"configDir": "~/.claude-b", "label": "Second"}]}`, nil, "Second", ""},
		{"the config's own, given", `{"accounts": [{"configDir": "~/.claude-b", "label": "Second"}]}`, []string{"--label", "second"}, "Second", ""},
		{"none in the config", `{"accounts": [{"configDir": "~/.claude-b"}]}`, nil, "B", ""},
		{
			"another one than the config's", `{"accounts": [{"configDir": "~/.claude-b", "label": "Second"}]}`,
			[]string{"--label", "B"},
			"", `"B" is not the account's label, which is "Second": accounts[0] "~/.claude-b"; leave --label out, or change the label in config.json, in projects too`,
		},
		{
			"another account's", `{"accounts": [{"configDir": "~/.claude-c", "label": "b"}]}`, nil,
			"", `"B" names another account: accounts[0] "~/.claude-c"; give this one another with --label`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.configure(tt.config)
			before := f.tree()

			got := f.run("", append([]string{"add", "b", "--purpose", "x", "--no-mcp", "--yes"}, tt.args...)...)

			if tt.refused != "" {
				mustEqual(t, "stderr", got.stderr, "loadline: "+f.configFile()+": "+tt.refused+". Nothing was changed\n")
				if got.code != 1 {
					t.Errorf("add = %d; want 1", got.code)
				}
				f.wantTree(before)
				return
			}
			account, err := f.config().AccountByLabel(tt.label)
			if err != nil || got.code != 0 || account.Label != tt.label || pathkey.Key(string(account.Dir(f.home))) != pathkey.Key(f.path(".claude-b")) {
				t.Errorf("add = %d, stderr %q, account %+v, %v; want it with the label %q", got.code, got.stderr, account, err, tt.label)
			}
		})
	}
}

// The launchers start the native install. Without one there are none, and the
// texts name a way that works.
func TestAccountsAdd_NoNativeClaudeSkipsLaunchers(t *testing.T) {
	f := newAccountsFixture(t)
	elsewhere := f.path("npm")
	if err := os.Mkdir(elsewhere, 0o700); err != nil {
		t.Fatal(err)
	}
	other := f.installClaude(elsewhere)
	if err := os.Remove(f.claude()); err != nil {
		t.Fatal(err)
	}
	f.configure(fmt.Sprintf(`{"claudePath": %q}`, other))

	got := f.run("", "add", "b", "--purpose", "x", "--yes")

	if got.code != 0 || got.stderr != "" {
		t.Errorf("add = %d, stderr %q; want 0 and none", got.code, got.stderr)
	}
	wantHas(t, "stdout", got.stdout, mcpSteps,
		"Note: No claude-b launchers: Claude Code's native install is not in ~/.local/bin. Run this account with loadline start in a folder assigned to it, "+
			"or set LOADLINE_ACCOUNT to its label and run loadline start.\n",
		"ready    "+f.path(".claude-b")+". Next: run loadline start with the environment variable LOADLINE_ACCOUNT set to \"B\", and sign in with this account's email.\n")
	wantLacks(t, "stdout", got.stdout, "'claude-b'")
	if names := filetest.Names(t, f.bin()); len(names) > 0 {
		t.Errorf("~/.local/bin holds %q; want nothing", names)
	}
	f.wantServersAdded("dock", "harbor")
}

// A command that the shell would not find, or that is another one, is not
// advised.
func TestAccountsAdd_NamesNoCommandThatStartsSomethingElse(t *testing.T) {
	const instead = "Next: run loadline start with the environment variable LOADLINE_ACCOUNT set to \"B\""
	t.Run("not on PATH", func(t *testing.T) {
		f := newAccountsFixture(t)
		t.Setenv("PATH", f.path("nothing"))
		wantHas(t, "stdout", f.mustRun("add", "b", "--purpose", "x").stdout, instead)
	})
	t.Run("another folder comes first", func(t *testing.T) {
		f := newAccountsFixture(t)
		f.write("tools/"+filepath.Base(accountsetup.Launchers(f.layout())[0].Path), "mine")
		t.Setenv("PATH", f.path("tools")+string(os.PathListSeparator)+f.bin())
		wantHas(t, "stdout", f.mustRun("add", "b", "--purpose", "x").stdout, instead)
	})
	t.Run("the user's own", func(t *testing.T) {
		f := newAccountsFixture(t)
		launcher := accountsetup.Launchers(f.layout())[0].Path
		f.write(".local/bin/"+filepath.Base(launcher), "mine")
		got := f.run("", "add", "b", "--purpose", "x", "--yes")
		if got.code != 0 {
			t.Errorf("add = %d; want 0", got.code)
		}
		wantHas(t, "stdout", got.stdout, instead)
		mustEqual(t, "stderr", got.stderr, "loadline: warning: "+launcher+" exists with other content; leaving it alone\n")
	})
}

// A terminal opened elsewhere does not look in the folder that add runs in.
func TestAccountsAdd_NamesTheLauncherOnPATHWhateverTheWorkingFolderHolds(t *testing.T) {
	f := newAccountsFixture(t)
	f.write("work/"+filepath.Base(accountsetup.Launchers(f.layout())[0].Path), "mine")
	t.Chdir(f.path("work"))
	// Some shells set it, and Windows then skips the working folder by itself.
	const skipWorkDir = "NoDefaultCurrentDirectoryInExePath"
	t.Setenv(skipWorkDir, "")
	if err := os.Unsetenv(skipWorkDir); err != nil {
		t.Fatal(err)
	}

	got := f.mustRun("add", "b", "--purpose", "x")

	wantHas(t, "stdout", got.stdout, "Next: run 'claude-b' and sign in with this account's email.\n")
}

func TestAccountsAdd_KeepsAHistoryOfTheAccountsOwn(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude-b/history.jsonl", "account b's prompts\n")
	f.write(".claude-b/settings.json", `{"cleanupPeriodDays": 20}`)
	f.write(".claude/settings.json", `{"cleanupPeriodDays": 365}`)

	got := f.run("y\n", "add", "b", "--purpose", "x", "--no-mcp")

	if got.code != 0 {
		t.Errorf("add = %d; want 0", got.code)
	}
	var history, settings string
	for _, name := range filetest.Names(t, f.path(".claude-b")) {
		if strings.HasPrefix(name, "history.jsonl.unlinked-") {
			history = name
		}
		if strings.HasPrefix(name, "settings.json.loadline-") {
			settings = name
		}
	}
	if history == "" || f.read(".claude-b/"+history) != "account b's prompts\n" {
		t.Errorf("the account's own history is in %q; want it whole", history)
	}
	if settings == "" || f.read(".claude-b/"+settings) != `{"cleanupPeriodDays": 20}` {
		t.Errorf("the settings as they were are in %q; want them whole", settings)
	}
	wantHas(t, "stdout", got.stdout, "  set      cleanupPeriodDays to 365 in settings.json (was 20)\n", "  linked   projects\n",
		"  moved    history.jsonl to history.jsonl.unlinked-", closeSessionsLine+"Apply these changes? [y/N] ",
		"The settings as they were are in "+f.path(".claude-b/"+settings)+".\n",
		"The prompts that this account had are in "+f.path(".claude-b/"+history)+".\n", "ready    ")
	wantHas(t, "stderr", got.stderr, "loadline: warning: "+f.path(".claude-b/history.jsonl")+" is a file of its own and not ")
	f.wantShared()
}

func TestAccountsAdd_StopsAtSettingsItCannotRead(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude/settings.json", `{"cleanupPeriodDays": 365`)
	before := f.tree()
	got := f.run("", "add", "b", "--purpose", "x", "--yes")
	if got.code != 1 || !strings.Contains(got.stderr, f.path(".claude/settings.json")+" cannot be read by Loadline (it is not valid JSON)") {
		t.Errorf("add = %d, stderr %q; want 1, and the file named", got.code, got.stderr)
	}
	f.wantTree(before)
}

// The steps come first, then the config, and claude last: an account that the
// config names can be started, and claude makes the folder it is told of.
func TestAccountsAdd_GoesOnAfterARunThatStoppedAnywhere(t *testing.T) {
	stopped := errors.New("stopped here")
	count := strings.Count(newAccountsFixture(t).newAccountSteps(), "\n")
	for done := range count {
		t.Run(fmt.Sprintf("after %d steps", done), func(t *testing.T) {
			f := newAccountsFixture(t)
			config := f.read("../loadline/config.json")
			t.Run("stopped", func(t *testing.T) {
				accountcmd.SetAccountSteps(t, func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error) {
					applied, err := accountsetup.Apply(ctx, steps[:min(done, len(steps))])
					return applied, errors.Join(err, stopped)
				})
				got := f.run("", "add", "b", "--purpose", "Client work", "--yes")
				if got.code != 1 {
					t.Errorf("add = %d; want 1", got.code)
				}
				mustEqual(t, "stderr", got.stderr, "loadline: stopped here\n"+
					"loadline: the account is not set up yet, and "+f.configFile()+" is as it was."+goesOnOnceRight)
				if done > 0 {
					wantHas(t, "stdout", got.stdout, "Done before that:\n  created  "+f.path(".claude-b")+"\n")
				}
				wantLacks(t, "stdout", got.stdout, "ready")
			})
			if f.read("../loadline/config.json") != config || len(f.mcpCalls()) != 0 {
				t.Error("the config was written or claude was run, though the folder was not ready")
			}

			if got := f.run("", "add", "b", "--purpose", "Client work", "--yes"); got.code != 0 || got.stderr != "" {
				t.Errorf("the next add = %d, stderr %q; want 0 and none", got.code, got.stderr)
			}
			f.wantShared()
			f.wantServersAdded("dock", "harbor")
			if len(f.config().Accounts) != 2 {
				t.Errorf("the accounts are %+v; want B among them", f.config().Accounts)
			}
		})
	}
}

// While the question waits, somebody can edit the config. Then the account is not
// entered there, and claude is not asked to add a server to it either.
func TestAccountsAdd_KeepsAConfigThatChangedMeanwhile(t *testing.T) {
	f := newAccountsFixture(t)
	f.setServers("dock")
	accountcmd.SetAccountSteps(t, func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error) {
		f.configure(`{"accounts": [{"configDir": "~/.claude", "label": "First"}]}`)
		return accountsetup.Apply(ctx, steps)
	})

	got := f.run("", "add", "b", "--purpose", "x", "--yes")

	mustEqual(t, "stderr", got.stderr, "loadline: "+f.configFile()+": the file changed after it was read\n"+
		"loadline: the account's folder is set up, but the account is not entered in "+f.configFile()+" yet."+goesOn)
	if accounts := f.config().Accounts; got.code != 1 || len(accounts) != 1 || accounts[0].Label != "First" {
		t.Errorf("add = %d, and the accounts are %+v; want 1, and the edit kept", got.code, accounts)
	}
	f.wantServersAdded()

	// An account that is entered there is not said to be missing.
	f.configure(`{"accounts": [{"configDir": "~/.claude-b", "label": "B", "purpose": "Client work"}]}`)
	got = f.run("", "add", "b", "--purpose", "Research", "--yes")
	mustEqual(t, "stderr", got.stderr, "loadline: "+f.configFile()+": the file changed after it was read\n"+
		"loadline: the account's folder is set up, but its entry in "+f.configFile()+" is not changed yet."+goesOn)
	if got.code != 1 {
		t.Errorf("add = %d; want 1", got.code)
	}
}

// A file system without hard links has everything shared but the history.
func TestAccountsAdd_SaysWhatCouldNotBeShared(t *testing.T) {
	f := newAccountsFixture(t)
	accountcmd.SetAccountSteps(t, func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error) {
		applied, err := accountsetup.Apply(ctx, steps)
		applied.Warnings = append(applied.Warnings, "history.jsonl is not shared: it cannot be hard-linked")
		return applied, err
	})

	got := f.run("", "add", "b", "--purpose", "x", "--no-mcp", "--yes")

	mustEqual(t, "stderr", got.stderr, "loadline: warning: history.jsonl is not shared: it cannot be hard-linked\n")
	if got.code != 0 {
		t.Errorf("add = %d; want 0", got.code)
	}
}

func (f *accountsFixture) setServers(names ...string) {
	f.t.Helper()
	servers := map[string]json.RawMessage{}
	for _, name := range names {
		servers[name] = json.RawMessage(`{"command": "x", "env": {"TOKEN": "s3cret"}}`)
	}
	state, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		f.t.Fatal(err)
	}
	f.write(".claude.json", string(state))
}

// What claude answers says little. The account's own file says what it has.
func TestAccountsAdd_SaysWhichServersTheAccountHas(t *testing.T) {
	const (
		again   = "loadline: run the command again to add the MCP servers that are missing, or with --no-mcp, which leaves them out\n"
		unshown = "loadline: what claude said is not shown, because that can hold keys. " +
			"To see it, add the server to this account yourself with claude mcp add-json, from stdin\n" +
			"loadline: run the command again once that is right, or with --no-mcp, which leaves them out\n"
	)
	notThere := func(name, why string) string {
		return "loadline: MCP server " + name + " is not in this account: " + why + "\n"
	}
	for _, tt := range []struct {
		name    string
		servers []string
		code    int
		has     string
		stderr  string
	}{
		{
			"one is refused",
			[]string{"dock", refusedServer},
			1, "This account has the MCP server dock now.\n" + signInsLine,
			notThere(refusedServer, "claude exited 1 adding MCP server refused") + unshown,
		},
		{
			"two fail for two reasons",
			[]string{lostServer, refusedServer},
			1, "",
			notThere(lostServer, "claude ended as if it had added it") + notThere(refusedServer, "claude exited 1 adding MCP server refused") + unshown,
		},
		{"one is lost", []string{lostServer}, 1, "", notThere(lostServer, "claude ended as if it had added it") + again},
		{"another session was first", []string{takenServer}, 0, oneServerLine + "This account has the MCP server taken now.\n" + signInsLine, ""},
		{
			"names that claude takes no more",
			[]string{"dock", "my server", "-x", "a\x1bb", "a;b", ""},
			0, oneServerLine + "This account has the MCP server dock now.\n" + signInsLine,
			"loadline: warning: these MCP servers are not copied, because claude takes no such name: \"\", \"-x\", \"a b\", \"a;b\", \"my server\"\n",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAccountsFixture(t)
			f.setServers(tt.servers...)

			got := f.run("", "add", "b", "--purpose", "x", "--yes")

			if got.code != tt.code {
				t.Errorf("add = %d; want %d", got.code, tt.code)
			}
			mustEqual(t, "stderr", got.stderr, tt.stderr)
			wantHas(t, "stdout", got.stdout, tt.has+"ready    ")
			if tt.has == "" {
				wantLacks(t, "stdout", got.stdout, "This account has", "sign-ins")
			}
			if len(f.config().Accounts) != 2 {
				t.Error("the account is not in the config")
			}
		})
	}
}

// Then nothing tells which servers are missing, and another run cannot add any.
func TestAccountsAdd_SaysWhenItCannotTellWhichServersTheAccountHas(t *testing.T) {
	f := newAccountsFixture(t)
	f.setServers(brokenServer)

	got := f.run("", "add", "b", "--purpose", "x", "--yes")

	if got.code != 1 {
		t.Errorf("add = %d; want 1", got.code)
	}
	mustEqual(t, "stderr", nearByte.ReplaceAllString(got.stderr, "(near byte N)"), "loadline: cannot tell which MCP servers this account has now: read "+
		f.path(".claude-b/.claude.json")+": it is broken: it ends before its JSON does (near byte N). "+
		"Run the command again once that is right: it adds those that are missing. --no-mcp leaves them out.\n")
	wantLacks(t, "stdout", got.stdout, "This account has")
}

// A claude that cannot take the servers is found out before the account is made,
// whether or not there is a question to answer.
func TestAccountsAdd_RefusesAClaudeTooOldForTheServers(t *testing.T) {
	const updateFirst = "loadline: this claude is 2.1.326, and adding MCP servers takes 2.1.327 or later. Nothing was changed. " +
		"Update Claude Code and run the command again; --no-mcp leaves the servers out\n"
	f := newAccountsFixture(t)
	t.Setenv(claudeVersionVar, "2.1.326 (Claude Code)")
	before := f.tree()

	for _, flags := range [][]string{{"--yes"}, {"--dry-run"}, nil} {
		got := f.run("y\n", append([]string{"add", "b", "--purpose", "x"}, flags...)...)
		if got.code != 1 || got.stdout != "" {
			t.Errorf("add %q = %d, stdout %q; want 1 and none", flags, got.code, got.stdout)
		}
		mustEqual(t, "stderr", got.stderr, updateFirst)
		f.wantTree(before)
	}
	if calls := f.mcpCalls(); len(calls) > 0 {
		t.Errorf("claude was asked to add servers: %+v", calls)
	}

	f.mustRun("add", "b", "--purpose", "x", "--no-mcp")
	t.Setenv(claudeVersionVar, "2.1.327 (Claude Code)")
	f.mustRun("add", "b")
	f.wantServersAdded("dock", "harbor")
}

func TestAccountsAdd_AsksForNoVersionWithoutServersToCopy(t *testing.T) {
	f := newAccountsFixture(t)
	asked := func() bool {
		_, err := os.Stat(f.calls + "-version")
		return err == nil
	}
	f.mustRun("add", "b", "--purpose", "x", "--no-mcp")
	f.write(".claude-b/.claude.json", f.read(".claude.json"))
	f.mustRun("add", "b")
	if asked() {
		t.Error("claude was asked for its version though no server is missing")
	}
	f.write(".claude-b/.claude.json", "{}")
	f.mustRun("add", "b")
	if !asked() {
		t.Error("claude was not asked for its version before it was given servers")
	}
}

// A claude that prints no version is tried, and what the account has then tells.
func TestAccountsAdd_TriesAClaudeOfUnknownVersion(t *testing.T) {
	f := newAccountsFixture(t)
	t.Setenv(claudeVersionVar, "a build of my own")
	f.mustRun("add", "b", "--purpose", "x")
	f.wantServersAdded("dock", "harbor")
}

func TestAccountsAdd_SaysWhenClaudeDoesNotStart(t *testing.T) {
	f := newAccountsFixture(t)
	f.setServers("dock")
	f.write("broken.exe", "no program")
	f.configure(fmt.Sprintf(`{"claudePath": %q}`, f.path("broken.exe")))

	got := f.run("", "add", "b", "--purpose", "x", "--yes")

	if got.code != 1 {
		t.Errorf("add = %d; want 1", got.code)
	}
	mustEqual(t, "stderr", got.stderr, ""+
		"loadline: MCP server dock is not in this account: claude could not be started to add MCP server dock\n"+
		"loadline: the claude that Loadline tried is "+f.path("broken.exe")+". loadline doctor shows why it does not start, and claudePath in "+f.configFile()+" names another one\n"+
		"loadline: run the command again once that is right, or with --no-mcp, which leaves them out\n")
	wantHas(t, "doctor's stdout", run(t, "doctor", "--config-dir", f.path(".claude")).stdout, f.path("broken.exe"))
}

var nearByte = regexp.MustCompile(`\(near byte \d+\)`)

func TestAccountsAdd_WithoutServersItCanCopy(t *testing.T) {
	for _, tt := range []struct {
		name           string
		change         func(f *accountsFixture)
		code           int
		stdout, stderr string
	}{
		{"none", func(f *accountsFixture) { f.write(".claude.json", `{"numStartups": 3}`) }, 0, "", ""},
		{
			"no file", func(f *accountsFixture) { f.remove(".claude.json") }, 0,
			"Note: No MCP servers are copied: there is no MAINSTATE.\n", "",
		},
		{
			"a broken file", func(f *accountsFixture) { f.write(".claude.json", `{"mcpServers": {"dock": {"token": "s3cret"`) }, 1, "",
			"loadline: warning: MCP servers are not copied: read MAINSTATE: it is broken: it ends before its JSON does (near byte N). " +
				"Run the command again once that is right; --no-mcp leaves them out.\n",
		},
		{
			"a broken file of the account's own", func(f *accountsFixture) { f.write(".claude-b/.claude.json", `{"a": `) }, 1, "",
			"loadline: warning: MCP servers are not copied: read OWNSTATE: it is broken: it ends before its JSON does (near byte N). " +
				"Run the command again once that is right; --no-mcp leaves them out.\n",
		},
		{
			"no claude", func(f *accountsFixture) {
				f.configure(`{"claudePath": "loadline-test-no-such-claude"}`)
			}, 1, "",
			"loadline: warning: the MCP servers dock, harbor are not copied: ",
		},
		{
			"no claude where the config says", func(f *accountsFixture) {
				f.configure(fmt.Sprintf(`{"claudePath": %q}`, f.path("gone.exe")))
			}, 1, "",
			"loadline: warning: the MCP servers dock, harbor are not copied: ",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := newAccountsFixture(t)
			tt.change(f)

			got := f.run("", "add", "b", "--purpose", "x", "--yes")

			paths := strings.NewReplacer("MAINSTATE", f.path(".claude.json"), "OWNSTATE", f.path(".claude-b/.claude.json"))
			if got.code != tt.code {
				t.Errorf("add = %d; want %d", got.code, tt.code)
			}
			// How near is up to the decoder.
			stderr := nearByte.ReplaceAllString(got.stderr, "(near byte N)")
			if want := paths.Replace(tt.stderr); want == "" && stderr != "" || !strings.HasPrefix(stderr, want) {
				t.Errorf("stderr is\n%s\nwant\n%s", stderr, want)
			}
			wantHas(t, "stdout", got.stdout, paths.Replace(tt.stdout), "ready    ")
			wantLacks(t, "stdout", got.stdout, "  mcp  ", "sign-ins")
			if len(f.mcpCalls()) > 0 || len(f.config().Accounts) != 2 && !strings.HasPrefix(tt.name, "no claude") {
				t.Errorf("claude ran %d times, and the accounts are %+v", len(f.mcpCalls()), f.config().Accounts)
			}
			f.wantShared()

			// The next run has nothing to do, and says so only when that is all.
			again := f.run("", "add", "b", "--yes")
			last := "Nothing left to do for account \"B\" in "
			if tt.code != 0 {
				last = "Everything but the MCP servers is set up for account \"B\" in "
			}
			if again.code != tt.code || again.stdout != paths.Replace(tt.stdout)+last+f.path(".claude-b")+".\n" {
				t.Errorf("another add = %d, stdout\n%s\nwant %d and that line", again.code, again.stdout, tt.code)
			}
		})
	}
}

func TestAccountsAdd_NoMCPReadsNoStateFile(t *testing.T) {
	f := newAccountsFixture(t)
	f.write(".claude.json", `{`)
	got := f.mustRun("add", "b", "--purpose", "x", "--no-mcp")
	wantLacks(t, "stdout", got.stdout, "  mcp  ", "MCP server")
}

func TestAccountsAdd_SaysWhatACtrlCLeavesOut(t *testing.T) {
	f := newAccountsFixture(t)
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	var stdout, stderr bytes.Buffer
	atTheServers := afterWrite{&stdout, func() {
		if strings.Contains(stdout.String(), "Adding 2 MCP servers with claude") {
			interrupt()
		}
	}}

	code := cli.Run(ctx, []string{"accounts", "add", "b", "--purpose", "x", "--yes"}, console.IO{In: strings.NewReader(""), Out: atTheServers, Err: &stderr}, sealedPlatform)

	if code != 1 {
		t.Errorf("add = %d; want 1", code)
	}
	mustEqual(t, "stderr", stderr.String(), ""+
		"loadline: MCP server dock is not in this account: interrupted before claude was asked to add it\n"+
		"loadline: MCP server harbor is not in this account: interrupted before claude was asked to add it\n"+
		"loadline: run the command again to add the MCP servers that are missing, or with --no-mcp, which leaves them out\n")
	wantLacks(t, "stdout", stdout.String(), secretText)
	if len(f.config().Accounts) != 2 {
		t.Error("the account is not in the config, though its folder is ready")
	}
}

func TestAccountsAdd_NeedsAMainAccount(t *testing.T) {
	f := newAccountsFixture(t)
	if err := os.Rename(f.path(".claude"), f.path("kept")); err != nil {
		t.Fatal(err)
	}
	before := f.tree()
	got := f.run("y\n", "add", "b", "--purpose", "x")
	if got.code != 1 || got.stderr != "loadline: ~/.claude does not exist; run claude once, then add accounts\n" || got.stdout != "" {
		t.Errorf("add = %d, stdout %q, stderr %q; want 1, and what to do first", got.code, got.stdout, got.stderr)
	}
	f.wantTree(before)
}

// installProgram puts a Loadline binary of content into the data directory,
// where install keeps the one every hook runs, and returns its path.
func (f *accountsFixture) installProgram(content string) string {
	f.t.Helper()
	exe := "loadline"
	if runtime.GOOS == "windows" {
		exe = "loadline.exe"
	}
	bin := filepath.Join(f.loadlineHome, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		f.t.Fatal(err)
	}
	program := filepath.Join(bin, exe)
	if err := os.WriteFile(program, []byte(content), 0o700); err != nil { //nolint:gosec // G306: a file of the test's own
		f.t.Fatal(err)
	}
	return program
}

// installThisProgram installs the program that is running, and returns the path
// of the installed one.
func (f *accountsFixture) installThisProgram() string {
	f.t.Helper()
	running, err := os.Executable()
	if err != nil {
		f.t.Fatal(err)
	}
	content, err := os.ReadFile(running)
	if err != nil {
		f.t.Fatal(err)
	}
	return f.installProgram(string(content))
}

const installedIsAnotherLine = "The installed Loadline is another version, which may not be able to read what this " +
	"command writes to config.json. Run loadline install first, then this command again.\n"

// When the installed binary is a different program than the one now running,
// accounts add changes no account and says to run install first, because what it
// would write to config.json may be unreadable to the installed hooks and
// server until install replaces them.
func TestAccountsAdd_RefusesWhenAnotherProgramIsInstalled(t *testing.T) {
	for _, flags := range [][]string{{"--yes"}, {"--dry-run"}} {
		t.Run(strings.Join(flags, " "), func(t *testing.T) {
			f := newAccountsFixture(t)
			f.installProgram("the loadline of an earlier install")
			// Planning the account would say that this is in the way.
			f.write(".claude-work/skills/own.md", "a skill of this account alone")
			before := f.tree()

			got := f.run("y\n", append([]string{"add", "work", "--purpose", "client work", "--no-mcp"}, flags...)...)

			if got.code != 1 || got.stderr != installedIsAnotherLine || got.stdout != "" {
				t.Errorf("add = %d, stdout %q, stderr %q; want 1 and the exact refusal on stderr", got.code, got.stdout, got.stderr)
			}
			f.wantTree(before)
		})
	}
}

// Nothing installed is not a different program: install would add the binary,
// not replace one, so accounts add goes ahead as before.
func TestAccountsAdd_ProceedsWhenNothingIsInstalled(t *testing.T) {
	f := newAccountsFixture(t)
	got := f.run("y\n", "add", "work", "--purpose", "client work", "--no-mcp")
	if got.code != 0 || strings.Contains(got.stdout+got.stderr, installedIsAnotherLine) {
		t.Errorf("add = %d, stdout %q; want it to go ahead with no refusal", got.code, got.stdout)
	}
}

// The installed binary that is this one, byte for byte, is not another
// program, so accounts add goes ahead.
func TestAccountsAdd_ProceedsWhenTheInstalledProgramIsThisOne(t *testing.T) {
	f := newAccountsFixture(t)
	f.installThisProgram()
	got := f.run("y\n", "add", "work", "--purpose", "client work", "--no-mcp")
	if got.code != 0 || strings.Contains(got.stdout+got.stderr, installedIsAnotherLine) {
		t.Errorf("add = %d, stdout %q; want it to go ahead with no refusal", got.code, got.stdout)
	}
}
