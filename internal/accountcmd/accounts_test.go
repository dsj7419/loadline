package accountcmd_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/outputtest"
	"github.com/dsj7419/loadline/internal/porttest"
)

// mcpCallsVar names the folder in which a claude that adds MCP servers writes
// how it was called.
const mcpCallsVar = "LOADLINE_TEST_MCP_CALLS"

// claudeVersionVar has such a claude print another version than its own.
const claudeVersionVar = "LOADLINE_TEST_CLAUDE_VERSION"

// The MCP servers that such a claude does not add as it is asked to.
const (
	refusedServer = "refused" // it exits 1
	lostServer    = "lost"    // it says that it added it
	takenServer   = "taken"   // another session adds it first, and it exits 1
	brokenServer  = "broken"  // it stops halfway through the account's file
	switchServer  = "switch"  // it adds it, and then the account's folder leads to where that is now
	awayServer    = "away"    // it adds it, and then the account's folder leads to an empty one
)

// mcpCall is how claude was called to add an MCP server.
type mcpCall struct {
	Args, Env []string
	ConfigDir string
	Stdin     string
}

// playMCPClaude returns at once, unless this process is a claude that a test has
// add MCP servers. Then it adds one as claude does, and ends.
func playMCPClaude() {
	calls := os.Getenv(mcpCallsVar)
	if calls == "" || !hermetictest.AsClaude() {
		return
	}
	version := cmp.Or(os.Getenv(claudeVersionVar), "2.1.358 (Claude Code)")
	if slices.Equal(os.Args[1:], []string{"--version"}) {
		fmt.Println(version)
		// Beside the folder of the calls, which holds one file for each server.
		if err := os.WriteFile(calls+"-version", nil, 0o600); err != nil { //nolint:gosec // G703: a file of the test's own
			fmt.Fprintln(os.Stderr, "stand-in for claude:", err)
			os.Exit(99)
		}
		os.Exit(0)
	}
	code, err := addMCPServer(calls, version)
	if err != nil {
		fmt.Fprintln(os.Stderr, "stand-in for claude:", err)
		code = 99
	}
	os.Exit(code)
}

func addMCPServer(calls, version string) (int, error) {
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 0, err
	}
	if len(os.Args) != 7 || os.Args[1] != "mcp" {
		return 0, fmt.Errorf("run with %q, and not to add an MCP server", os.Args[1:])
	}
	call := mcpCall{Args: os.Args[1:], Env: os.Environ(), ConfigDir: os.Getenv("CLAUDE_CONFIG_DIR"), Stdin: string(input)}
	encoded, err := json.Marshal(call)
	if err != nil {
		return 0, err
	}
	made, err := os.ReadDir(calls)
	if err != nil {
		return 0, err
	}
	if err := os.WriteFile(filepath.Join(calls, fmt.Sprintf("%02d", len(made))), encoded, 0o600); err != nil { //nolint:gosec // G703: a file of the test's own
		return 0, err
	}
	// Before 2.1.327, claude takes no definition from its stdin, and - is none.
	var patch int
	if n, _ := fmt.Sscanf(version, "2.1.%d", &patch); n == 1 && patch < 327 && call.Args[5] == "-" {
		_, _ = fmt.Fprintln(os.Stderr, "Invalid configuration: : Invalid input")
		return 1, nil
	}
	name := call.Args[4]
	if name == refusedServer {
		_, _ = fmt.Fprintf(os.Stderr, "Invalid configuration: %s\n", input)
		return 1, nil
	}
	if name == lostServer {
		return 0, nil
	}
	state := filepath.Join(call.ConfigDir, ".claude.json")
	saved := map[string]json.RawMessage{}
	if content, err := os.ReadFile(state); err == nil {
		if err := json.Unmarshal(content, &saved); err != nil {
			return 0, err
		}
	}
	servers := map[string]json.RawMessage{}
	if saved["mcpServers"] != nil {
		if err := json.Unmarshal(saved["mcpServers"], &servers); err != nil {
			return 0, err
		}
	}
	servers[name] = input
	if saved["mcpServers"], err = json.Marshal(servers); err != nil {
		return 0, err
	}
	content, err := json.Marshal(saved)
	if err != nil {
		return 0, err
	}
	if name == brokenServer {
		return 0, os.WriteFile(state, content[:len(content)-2], 0o600)
	}
	if name == takenServer {
		return 1, os.WriteFile(state, content, 0o600)
	}
	if err := os.WriteFile(state, content, 0o600); err != nil || name != switchServer && name != awayServer {
		return 0, err
	}
	leadsTo := call.ConfigDir + "-moved"
	if err := os.Rename(call.ConfigDir, leadsTo); err != nil {
		return 0, err
	}
	if name == awayServer {
		leadsTo = call.ConfigDir + "-empty"
		if err := os.Mkdir(leadsTo, 0o700); err != nil {
			return 0, err
		}
	}
	return 0, fslink.LinkDir(call.ConfigDir, leadsTo)
}

// accountsFixture is a computer on which the main account has been used, with
// Claude Code's native install and a config that lists the main account.
type accountsFixture struct {
	t                         *testing.T
	home, loadlineHome, calls string
	port                      int
	platform                  config.Platform
}

// secretText is in every secret of the fixture.
const secretText = "s3cret"

func newAccountsFixture(t *testing.T) *accountsFixture {
	t.Helper()
	root, err := fspath.FinalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &accountsFixture{
		t: t, home: filepath.Join(root, "home"), loadlineHome: filepath.Join(root, "loadline"), calls: filepath.Join(root, "calls"),
		port: porttest.Free(t), platform: sealedPlatform,
	}
	for _, folder := range []string{f.loadlineHome, f.calls, f.bin(), filepath.Join(f.home, ".claude", "projects", "harbor-api")} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Whatever the temporary folder passes down on this computer, Loadline's
	// folder admits only the user, as one that Loadline made does.
	if err := fsperm.Private(f.loadlineHome); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"skills/x.md": "a skill", "agents/pilot.md": "an agent", "commands/dock.md": "a command", "rules/tide.md": "a rule", "plugins/config.json": "{}",
		"projects/harbor-api/session.jsonl": "a transcript", "file-history/session/1": "a file",
		"history.jsonl": "a prompt\n", "CLAUDE.md": "Be brief.\n", "settings.json": `{"model": "opus"}`,
		".credentials.json": "the main account's sign-in",
	} {
		f.write(filepath.Join(".claude", name), content)
	}
	f.write(".claude.json", `{"primaryApiKey": "s3cret-key", "mcpServers": {
		"dock": {"type": "http", "url": "https://example.com/dock", "headers": {"Authorization": "s3cret-dock"}},
		"harbor": {"command": "harbor", "env": {"TOKEN": "s3cret-harbor"}}
	}}`)
	f.installClaude(f.bin())
	for name, value := range map[string]string{
		"HOME": f.home, "USERPROFILE": f.home, "LOADLINE_HOME": f.loadlineHome, "PATH": f.bin(), mcpCallsVar: f.calls,
		"APPDATA": filepath.Join(f.home, "roaming"), "LOCALAPPDATA": filepath.Join(f.home, "local"),
		"XDG_CONFIG_HOME": filepath.Join(f.home, ".config"), "XDG_STATE_HOME": filepath.Join(f.home, ".state"),
	} {
		t.Setenv(name, value)
	}
	f.configure(`{"accounts": [{"configDir": "~/.claude", "label": "Main"}]}`)
	return f
}

func (f *accountsFixture) bin() string { return filepath.Join(f.home, ".local", "bin") }

// installClaude puts the stand-in for claude into folder. It is another name of
// the one that the tests share, which is as big as the test binary.
func (f *accountsFixture) installClaude(folder string) string {
	f.t.Helper()
	shared := claudeStandIn(f.t)
	path := filepath.Join(folder, filepath.Base(shared))
	if err := os.Link(shared, path); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f *accountsFixture) claude() string {
	return filepath.Join(f.bin(), filepath.Base(claudeStandIn(f.t)))
}

func (f *accountsFixture) configFile() string {
	f.t.Helper()
	paths, err := f.platform.Paths()
	if err != nil {
		f.t.Fatal(err)
	}
	return paths.ConfigFile
}

// configure writes the config, with claude by its path unless contents has one.
func (f *accountsFixture) configure(contents string) {
	f.t.Helper()
	settings := map[string]any{"claudePath": f.claude()}
	if err := json.Unmarshal([]byte(contents), &settings); err != nil {
		f.t.Fatal(err)
	}
	encoded, err := json.MarshalIndent(settings, "", "  ")
	if err != nil {
		f.t.Fatal(err)
	}
	hermetictest.WriteConfig(f.t, f.configFile(), string(encoded), f.port)
}

func (f *accountsFixture) config() config.Config {
	f.t.Helper()
	cfg, err := config.Load(f.configFile(), f.home)
	if err != nil {
		f.t.Fatal(err)
	}
	return cfg
}

func (f *accountsFixture) path(name string) string {
	return filepath.Join(f.home, filepath.FromSlash(name))
}

// write makes the file name in the home directory, and the folders above it.
func (f *accountsFixture) write(name, content string) {
	f.t.Helper()
	path := f.path(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		f.t.Fatal(err)
	}
}

func (f *accountsFixture) read(name string) string {
	f.t.Helper()
	content, err := os.ReadFile(f.path(name))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(content)
}

func (f *accountsFixture) remove(name string) {
	f.t.Helper()
	if err := os.Remove(f.path(name)); err != nil {
		f.t.Fatal(err)
	}
}

// tree describes everything in the home directory and in Loadline's folder, no
// link followed.
func (f *accountsFixture) tree() map[string]string {
	f.t.Helper()
	found := map[string]string{}
	for _, top := range []string{f.home, f.loadlineHome} {
		files := os.DirFS(top)
		err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			is := "a folder"
			switch {
			case entry.IsDir():
			case entry.Name() == filepath.Base(claudeStandIn(f.t)):
				is = "claude"
			case entry.Type().IsRegular():
				content, err := fs.ReadFile(files, name)
				if err != nil {
					return err
				}
				is = "a file that holds " + string(content)
			default:
				target, err := fs.ReadLink(files, name)
				if err != nil {
					return err
				}
				is = "a link to " + target
			}
			found[filepath.Base(top)+"/"+name] = is
			return nil
		})
		if err != nil {
			f.t.Fatal(err)
		}
	}
	return found
}

// wantTree checks that nothing has changed since before, an earlier tree.
func (f *accountsFixture) wantTree(before map[string]string) {
	f.t.Helper()
	now := f.tree()
	for _, name := range slices.Sorted(maps.Keys(before)) {
		if now[name] != before[name] {
			f.t.Errorf("%s was %q and is %q", name, before[name], now[name])
		}
	}
	for _, name := range slices.Sorted(maps.Keys(now)) {
		if _, was := before[name]; !was {
			f.t.Errorf("%s is new: %q", name, now[name])
		}
	}
}

// run runs loadline accounts with args, answers the question with answer, and
// checks that nothing of a secret is shown anywhere.
func (f *accountsFixture) run(answer string, args ...string) result {
	f.t.Helper()
	return f.runIn(f.t.Context(), strings.NewReader(answer), args...)
}

func (f *accountsFixture) runIn(ctx context.Context, in io.Reader, args ...string) result {
	f.t.Helper()
	var got result
	var stdout, stderr bytes.Buffer
	printed := outputtest.Of(f.t, func() {
		got.code = cli.Run(ctx, append([]string{"accounts"}, args...), console.IO{In: in, Out: &stdout, Err: &stderr}, f.platform)
	})
	got.stdout, got.stderr = stdout.String(), stderr.String()
	if printed != "" {
		f.t.Errorf("printed or logged beside the command's own output was %q", printed)
	}
	if strings.Contains(got.stdout+got.stderr, secretText) {
		f.t.Errorf("a secret is shown:\n%s\n%s", got.stdout, got.stderr)
	}
	return got
}

// mustRun is run with --yes for a command that has to succeed and to warn of
// nothing.
func (f *accountsFixture) mustRun(args ...string) result {
	f.t.Helper()
	got := f.run("", append(args, "--yes")...)
	if got.code != 0 || got.stderr != "" {
		f.t.Fatalf("accounts %q = %d, stdout\n%s\nstderr\n%s", args, got.code, got.stdout, got.stderr)
	}
	return got
}

// mcpCalls are the runs of claude so far, in order.
func (f *accountsFixture) mcpCalls() []mcpCall {
	f.t.Helper()
	var calls []mcpCall
	for _, name := range filetest.Names(f.t, f.calls) {
		content, err := os.ReadFile(filepath.Join(f.calls, name))
		if err != nil {
			f.t.Fatal(err)
		}
		var call mcpCall
		if err := json.Unmarshal(content, &call); err != nil {
			f.t.Fatal(err)
		}
		calls = append(calls, call)
	}
	return calls
}

// layout is that of the account b.
func (f *accountsFixture) layout() accountsetup.Layout {
	f.t.Helper()
	layout, err := accountsetup.NewLayout(f.home, "b", f.bin(), runtime.GOOS == "windows")
	if err != nil {
		f.t.Fatal(err)
	}
	return layout
}

// wantHas checks that text, what is, holds each of parts in this order.
func wantHas(t *testing.T, what, text string, parts ...string) {
	t.Helper()
	rest := text
	for _, part := range parts {
		_, after, found := strings.Cut(rest, part)
		if !found {
			t.Errorf("%s lacks, in this place, %q:\n%s", what, part, text)
			return
		}
		rest = after
	}
}

func wantLacks(t *testing.T, what, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Errorf("%s holds %q:\n%s", what, part, text)
		}
	}
}

func TestAccounts_UsageErrors(t *testing.T) {
	f := newAccountsFixture(t)
	f.configure(`{"accounts": [{"configDir": "~/.claude-b", "label": "B", "purpose": "Client work"}, {"configDir": "~/.claude-c", "label": "C"}]}`)
	before := f.tree()
	for _, tt := range []struct {
		args []string
		says string
	}{
		{nil, "Usage: loadline accounts"},
		{[]string{"rename"}, `unknown command "rename"`},
		{[]string{"list", "b"}, `unexpected argument "b"`},
		{[]string{"list", "--json"}, "flag provided but not defined: --json"},
		{[]string{"add"}, "name one account"},
		{[]string{"add", "b", "c", "--purpose", "x"}, "name one account"},
		{[]string{"add", "b", "--purpose", "x", "c"}, "name one account"},
		{[]string{"add", "", "--purpose", "x"}, `"": an account's name is 1 to 16 lower-case letters and digits, and starts with a letter`},
		{[]string{"add", "B", "--purpose", "x"}, `"B": an account's name is`},
		{[]string{"add", "..", "--purpose", "x"}, `"..": an account's name is`},
		{[]string{"add", "b/c", "--purpose", "x"}, `"b/c": an account's name is`},
		{[]string{"add", "b\x1b[2J", "--purpose", "x"}, "an account's name is"},
		{[]string{"add", "b", "--frobnicate"}, "flag provided but not defined: --frobnicate"},
		{[]string{"add", "b", "--purpose", strings.Repeat("x", 41)}, "purpose is 41 characters, more than 40"},
		{[]string{"add", "b", "--purpose", "a\u202eb"}, "purpose holds the invisible character U+202E"},
		{[]string{"add", "b", "--purpose", "x", "--label", strings.Repeat("x", 33)}, "label is 33 characters, more than 32"},
		// An empty one is a slip, also where the config has another.
		{[]string{"add", "b", "--purpose", ""}, "--purpose must not be empty"},
		{[]string{"add", "b", "--label", " "}, "--label must not be empty"},
		{[]string{"add", "c"}, "--purpose is required: say what this account is for"},
		{[]string{"add", "d", "--dry-run"}, "--purpose is required: say what this account is for"},
		{[]string{"remove"}, "name one account"},
		{[]string{"remove", "b", "c"}, "name one account"},
		{[]string{"remove", "b", "--delete-folder"}, "flag provided but not defined: --delete-folder"},
		{[]string{"remove", ""}, `"": an account's name is`},
		{[]string{"remove", ".."}, `"..": an account's name is`},
		{[]string{"remove", "../.claude"}, `"../.claude": an account's name is`},
	} {
		got := f.run("y\n", tt.args...)
		if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, tt.says) || !strings.Contains(got.stderr, "Usage: loadline accounts") || strings.ContainsRune(got.stderr, '\x1b') {
			t.Errorf("accounts %q = %d, stdout %q, stderr\n%s\nwant 2, %q and the usage", tt.args, got.code, got.stdout, got.stderr, tt.says)
		}
	}
	f.wantTree(before)
}

func TestAccounts_Help(t *testing.T) {
	f := newAccountsFixture(t)
	for usage, commands := range map[string][][]string{
		"Usage: loadline accounts <command>\n":           {{"-h"}, {"--help"}, {"help"}},
		"Usage: loadline accounts add NAME [flags]\n":    {{"add", "-h"}, {"add", "b", "-h"}},
		"Usage: loadline accounts list\n":                {{"list", "-h"}},
		"Usage: loadline accounts remove NAME [flags]\n": {{"remove", "--help"}},
	} {
		for _, args := range commands {
			if got := f.run("", args...); got.code != 0 || !strings.HasPrefix(got.stdout, usage) || got.stderr != "" {
				t.Errorf("accounts %q = %d, stdout %q, stderr %q; want 0 and the usage on stdout", args, got.code, got.stdout, got.stderr)
			}
		}
	}
}

// Without the user's home directory or Loadline's own, the accounts could be
// other ones than the user's.
func TestAccounts_NeedAHome(t *testing.T) {
	for _, names := range [][]string{{"HOME", "USERPROFILE"}, {"LOADLINE_HOME"}} {
		f := newAccountsFixture(t)
		before := f.tree()
		for _, name := range names {
			t.Setenv(name, "home")
		}
		for _, args := range [][]string{{"add", "b", "--purpose", "x"}, {"list"}, {"remove", "b"}} {
			if got := f.run("y\n", args...); got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "absolute") {
				t.Errorf("with a relative %s, accounts %q = %d, stdout %q, stderr %q; want 1, and why", names[0], args, got.code, got.stdout, got.stderr)
			}
		}
		f.wantTree(before)
	}
}

// A config that Load refuses would be edited blindly, and accounts could be
// taken for others.
func TestAccounts_NeedAConfigThatLoads(t *testing.T) {
	f := newAccountsFixture(t)
	if err := os.WriteFile(f.configFile(), []byte(fmt.Sprintf(`{"port": %d, "acounts": []}`, f.port)), 0o600); err != nil {
		t.Fatal(err)
	}
	before := f.tree()
	for _, args := range [][]string{{"add", "b", "--purpose", "x"}, {"list"}, {"remove", "b"}} {
		got := f.run("y\n", args...)
		if got.code != 1 || !strings.HasPrefix(got.stderr, "loadline: fix config.json first: ") || !strings.Contains(got.stderr, f.configFile()) {
			t.Errorf("accounts %q = %d, stderr %q; want 1, and what is wrong with the config", args, got.code, got.stderr)
		}
	}
	f.wantTree(before)
}

func TestAccountsList_ShowsPurposeAndSharingInConfigOrderNeverUsage(t *testing.T) {
	f := newAccountsFixture(t)
	f.mustRun("add", "work", "--purpose", "Client work")
	f.mustRun("add", "half", "--purpose", "Half")
	f.remove(".claude-half/skills")
	f.write(".claude-own/settings.json", "{}")
	f.circle("loop")
	f.configure(`{
		"accounts": [
			{"configDir": "~/.claude-work", "label": "Work", "purpose": "Client work"},
			{"configDir": "~/.claude", "label": "Main", "dailyBudgetUSD": 12.5},
			{"configDir": "~/.claude-half"},
			{"configDir": "~/.claude-own", "label": "Own"},
			{"configDir": "~/.claude-gone", "label": "Gone"},
			{"configDir": "~/loop", "label": "Loop"}
		],
		"projects": [
			{"path": "~/code/work/**", "account": "Work"}, {"path": "~/code/other/**", "account": "work"}, {"path": "~/notes", "account": "Main"}
		]
	}`)
	before := f.tree()

	got := f.run("", "list")

	want := "" +
		"ACCOUNT  PURPOSE      FOLDER          SHARING     PROJECTS\n" +
		"Work     Client work  ~/.claude-work  shared      2\n" +
		"Main     -            ~/.claude       main        1\n" +
		"-        -            ~/.claude-half  incomplete  0\n" +
		"Own      -            ~/.claude-own   own files   0\n" +
		"Gone     -            ~/.claude-gone  no folder   0\n" +
		"Loop     -            ~/loop          unknown     0\n"
	if got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("list = %d, stderr %q, stdout\n%s\nwant\n%s", got.code, got.stderr, got.stdout, want)
	}
	f.wantTree(before)
}

func TestAccountsList_PutsTheMainAccountFirstWhenConfigDoesNotListIt(t *testing.T) {
	f := newAccountsFixture(t)
	for name, tt := range map[string]struct{ config, want string }{
		"no accounts": {`{}`, "" +
			"ACCOUNT  PURPOSE  FOLDER     SHARING  PROJECTS\n" +
			"-        -        ~/.claude  main     0\n"},
		"another account": {`{"accounts": [{"configDir": "~/.claude-b", "label": "B\u200d", "purpose": "Notes"}]}`, "" +
			"ACCOUNT  PURPOSE  FOLDER       SHARING    PROJECTS\n" +
			"-        -        ~/.claude    main       0\n" +
			"B\u200d       Notes    ~/.claude-b  no folder  0\n"},
		"a folder whose name breaks the line": {`{"accounts": [{"configDir": "~/.claude"}, {"configDir": "~/.claude-b\u2028c"}]}`, "" +
			"ACCOUNT  PURPOSE  FOLDER         SHARING    PROJECTS\n" +
			"-        -        ~/.claude      main       0\n" +
			"-        -        ~/.claude-b c  no folder  0\n"},
	} {
		f.configure(tt.config)
		if got := f.run("", "list"); got.code != 0 || got.stdout != tt.want || got.stderr != "" {
			t.Errorf("%s: list = %d, stderr %q, stdout\n%s\nwant\n%s", name, got.code, got.stderr, got.stdout, tt.want)
		}
	}

	// Entries that lead to it by other paths are listed, and nothing beside them.
	var entries []string
	for _, name := range []string{"claude", "again"} {
		f.link(name, ".claude")
		entries = append(entries, fmt.Sprintf(`{"configDir": %q}`, f.path(name)))
		f.configure(`{"accounts": [` + strings.Join(entries, ", ") + `]}`)
		if got := f.run("", "list"); strings.Count(got.stdout, "\n") != 1+len(entries) {
			t.Errorf("with %q, list =\n%s\nwant each of them once", entries, got.stdout)
		}
	}
}

func TestAccountsList_FailsWhenNothingCanBeShown(t *testing.T) {
	newAccountsFixture(t)
	var stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"accounts", "list"}, console.IO{Out: failingWriter{}, Err: &stderr}, sealedPlatform)
	if code != 1 || stderr.Len() == 0 {
		t.Errorf("list = %d, stderr %q; want 1, and why", code, stderr.String())
	}
}

func TestAccounts_ShowErrorsAsText(t *testing.T) {
	f := newAccountsFixture(t)
	turned := filepath.Join(filepath.Dir(f.home), "ho\u202eme")
	if err := os.MkdirAll(filepath.Join(turned, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", turned)
	t.Setenv("USERPROFILE", turned)
	got := f.run("", "remove", "zz")
	if got.code != 1 || !strings.Contains(got.stderr, "home") || strings.Contains(got.stderr, "\u202e") {
		t.Errorf("remove = %d, stderr %q; want 1, and the path without U+202E", got.code, got.stderr)
	}
}

// What accounts share is of interest once the config lists more than the main
// one, by whatever path it names that.
func TestDoctor_LooksAtWhatTheListedAccountsShare(t *testing.T) {
	f := newAccountsFixture(t)
	f.mustRun("add", "b", "--purpose", "x", "--no-mcp")
	f.write(".claude/settings.json", `{"cleanupPeriodDays": 365, "env": {"ANTHROPIC_API_KEY": "s3cret"}}`)
	doctor := func() string {
		t.Helper()
		return run(t, "doctor", "--config-dir", f.path(".claude")).stdout
	}

	wantHas(t, "doctor's stdout", doctor(),
		"! shared settings: "+f.path(".claude/settings.json")+" sets ANTHROPIC_API_KEY. ",
		"! transcripts: "+f.path(".claude-b/settings.json")+" has no cleanupPeriodDays")

	fspermtest.LinkFolder(t, f.path("claude"), f.path(".claude"))
	for _, main := range []string{"~/.claude", f.path("claude")} {
		f.configure(fmt.Sprintf(`{"accounts": [{"configDir": %q}]}`, main))
		wantLacks(t, "doctor's stdout", doctor(), "shared settings", "transcripts")
	}
}

// mustEqual compares two texts.
func mustEqual(t *testing.T, what, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s is\n%s\nwant\n%s", what, got, cmp.Or(want, "nothing"))
	}
}
