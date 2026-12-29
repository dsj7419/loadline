package accountcmd_test

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// openToRead opens path as an editor does that reads it. Windows lets others read
// it, but nobody replace it, until release.
func openToRead(tb testing.TB, path string) (release func()) {
	tb.Helper()
	holder, err := os.Open(path)
	if err != nil {
		tb.Fatal(err)
	}
	release = func() { _ = holder.Close() }
	tb.Cleanup(release)
	return release
}

// accountsHeld is a command that needs a file which another program has open.
type accountsHeld struct {
	name string
	args []string
	// settings says that it is the account's settings.json, and not config.json.
	settings bool
	hold     func(testing.TB, string) (release func())
	// accounts is how many the config has once the command is through.
	accounts int
	// says is what an interrupt has the command say, with FILE for the file and
	// CONFIG for config.json.
	says string
}

var accountsHeldCases = []accountsHeld{
	{
		name: "add reads the config", args: []string{"add", "c", "--purpose", "x", "--no-mcp", "--yes"}, hold: fspermtest.HoldAsRenaming, accounts: 3,
		says: "loadline: FILE" + waitInterrupted + ", so run the command again\n",
	},
	{
		name: "list reads the config", args: []string{"list"}, hold: fspermtest.HoldAsRenaming, accounts: 2,
		says: "loadline: FILE" + waitInterrupted + ", so run the command again\n",
	},
	{
		name: "remove reads the config", args: []string{"remove", "b", "--yes"}, hold: fspermtest.HoldAsRenaming, accounts: 1,
		says: "loadline: FILE" + waitInterrupted + ", so run the command again\n",
	},
	{
		name: "add replaces the account's settings", args: []string{"add", "b", "--no-mcp", "--yes"}, settings: true, hold: openToRead, accounts: 2,
		says: "loadline: FILE" + waitInterrupted + "\nloadline: the account is not changed as planned yet, and CONFIG is as it was." + goesOn,
	},
	{
		name: "add enters the account", args: []string{"add", "c", "--purpose", "x", "--no-mcp", "--yes"}, hold: openToRead, accounts: 3,
		says: "loadline: FILE" + waitInterrupted + "\nloadline: the account's folder is set up, but the account is not entered in CONFIG yet." + goesOn,
	},
	{
		name: "add changes the entry", args: []string{"add", "b", "--purpose", "Research", "--no-mcp", "--yes"}, hold: openToRead, accounts: 2,
		says: "loadline: FILE" + waitInterrupted + "\nloadline: the account's folder is set up, but its entry in CONFIG is not changed yet." + goesOn,
	},
	{
		name: "remove takes the account out", args: []string{"remove", "b", "--yes"}, hold: openToRead, accounts: 1,
		says: "loadline: FILE" + waitInterrupted + "\nloadline: the account shares nothing any more, but is still entered in CONFIG." + goesOn,
	},
}

const waitInterrupted = ": interrupted while it waited for another program to let go of the file; nothing was written to it"

// home is a home directory where the account b is set up, and path the file that
// is held. Where that is the account's settings, they need an edit.
func (h accountsHeld) home(t *testing.T) (f *accountsFixture, path string) {
	t.Helper()
	f = usedAccount(t)
	if !h.settings {
		return f, f.configFile()
	}
	f.write(".claude/settings.json", `{"cleanupPeriodDays": 365}`)
	f.write(".claude-b/settings.json", `{"model": "opus"}`)
	return f, f.path(".claude-b/settings.json")
}

func TestAccounts_WaitForAFileThatAnotherProgramHasOpen(t *testing.T) {
	for _, tt := range accountsHeldCases {
		t.Run(tt.name, func(t *testing.T) {
			f, path := tt.home(t)
			release := tt.hold(t, path)

			var got result
			synctest.Test(t, func(*testing.T) {
				time.AfterFunc(300*time.Millisecond, release)
				got = runIn(context.Background(), append([]string{"accounts"}, tt.args...)...)
			})

			if got.code != 0 || got.stderr != "" {
				t.Fatalf("accounts %q = %d, stderr:\n%s\nwant it to wait for %s", tt.args, got.code, got.stderr, path)
			}
			if tt.settings {
				wantHas(t, "the account's settings", f.read(".claude-b/settings.json"), "opus", "365")
			}
			if accounts := f.config().Accounts; len(accounts) != tt.accounts {
				t.Errorf("the accounts are %+v; want %d", accounts, tt.accounts)
			}
		})
	}
}

// A command that waits prints nothing, so people press Ctrl+C. It ends there,
// and what it says is true for what it has done by then.
func TestAccounts_AnInterruptEndsTheWait(t *testing.T) {
	for _, tt := range accountsHeldCases {
		t.Run(tt.name, func(t *testing.T) {
			f, path := tt.home(t)
			config := f.read("../loadline/config.json")
			release := tt.hold(t, path)

			var got result
			var took time.Duration
			synctest.Test(t, func(*testing.T) {
				ctx, interrupt := context.WithCancel(context.Background())
				defer interrupt()
				time.AfterFunc(250*time.Millisecond, interrupt)
				time.AfterFunc(time.Second, release)
				start := time.Now()
				got = runIn(ctx, append([]string{"accounts"}, tt.args...)...)
				took = time.Since(start)
				time.Sleep(2 * time.Second)
			})

			mustEqual(t, "stderr", got.stderr, strings.NewReplacer("FILE", path, "CONFIG", f.configFile()).Replace(tt.says))
			if got.code != 1 {
				t.Errorf("accounts %q = %d; want 1", tt.args, got.code)
			}
			if took > 500*time.Millisecond {
				t.Errorf("accounts %q ended after %v; want it to end soon after the interrupt at 250 ms", tt.args, took)
			}
			if f.read("../loadline/config.json") != config {
				t.Error("the config was written, after the interrupt")
			}
		})
	}
}

// The whole of what the commands say when the program does not let go: why, what
// is done by then, and once what to do.
func TestAccounts_SayWhatAFileHeldForGoodLeavesUndone(t *testing.T) {
	const refused = "loadline: VERB FILE: another program may have it open, or you may not have the right to VERB it; " +
		"nothing was written to it, so close that program or correct the file's permissions, and try again: CAUSE\n"
	for _, tt := range accountsHeldCases {
		verb := "read"
		_, state, writes := strings.Cut(tt.says, waitInterrupted+"\n")
		if writes {
			verb = "replace"
		}
		t.Run(tt.name, func(t *testing.T) {
			f, path := tt.home(t)
			tt.hold(t, path)

			var got result
			synctest.Test(t, func(*testing.T) {
				got = runIn(context.Background(), append([]string{"accounts"}, tt.args...)...)
			})

			says := regexp.MustCompile(`: (rename|open) .*\n`).ReplaceAllString(got.stderr, ": CAUSE\n")
			want := refused + strings.Replace(state, goesOn, goesOnOnceRight, 1)
			mustEqual(t, "stderr", says, strings.NewReplacer("VERB", verb, "FILE", path, "CONFIG", f.configFile()).Replace(want))
			if got.code != 1 {
				t.Errorf("accounts %q = %d; want 1", tt.args, got.code)
			}
		})
	}
}
