package accountcmd_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/accountcmd"
	"github.com/dsj7419/loadline/internal/accountsetup"
)

const (
	// goesOn ends the text of a command that nothing keeps from running again,
	// and goesOnOnceRight that of one that met something to put right first.
	goesOn          = " Run the command again: it goes on from here.\n"
	goesOnOnceRight = " Once that is right, the next run goes on from here.\n"
)

// interruptedAfter returns the context of a command that Ctrl+C reaches once done
// of its steps are taken.
func interruptedAfter(t *testing.T, done int) context.Context {
	t.Helper()
	ctx, interrupt := context.WithCancel(t.Context())
	t.Cleanup(interrupt)
	accountcmd.SetAccountSteps(t, func(ctx context.Context, steps []accountsetup.Step) (accountsetup.Applied, error) {
		first, err := accountsetup.Apply(ctx, steps[:done])
		if err != nil {
			return first, err
		}
		interrupt()
		rest, err := accountsetup.Apply(ctx, steps[done:])
		return accountsetup.Applied{Steps: slices.Concat(first.Steps, rest.Steps), Warnings: rest.Warnings}, err
	})
	return ctx
}

func TestAccountsAdd_AnInterruptBeginsNothingMore(t *testing.T) {
	all := strings.Count(newAccountsFixture(t).newAccountSteps(), "\n")
	for _, done := range []int{0, 1, 3, all - 1, all} {
		t.Run(fmt.Sprintf("after %d steps", done), func(t *testing.T) {
			f := newAccountsFixture(t)
			config := f.read("../loadline/config.json")
			t.Run("interrupted", func(t *testing.T) {
				got := f.runIn(interruptedAfter(t, done), strings.NewReader(""), "add", "b", "--purpose", "Client work", "--yes")

				state := "the account is not set up yet, and " + f.configFile() + " is as it was."
				if done == all {
					state = "the account's folder is set up, but the account is not entered in " + f.configFile() + " yet."
				}
				mustEqual(t, "stderr", got.stderr, "loadline: interrupted\nloadline: "+state+goesOn)
				if got.code != 1 {
					t.Errorf("add = %d; want 1", got.code)
				}
				_, after, _ := strings.Cut(got.stdout, "Done before that:\n")
				if done == all {
					done = 0
				}
				if said := strings.Count(after, "\n"); said != done {
					t.Errorf("add says that %d steps are done; want %d:\n%s", said, done, got.stdout)
				}
				wantLacks(t, "stdout", got.stdout, "ready", "Adding")
			})
			if f.read("../loadline/config.json") != config || len(f.mcpCalls()) != 0 {
				t.Error("the config was written or claude was run, after the interrupt")
			}

			f.mustRun("add", "b", "--purpose", "Client work")
			f.wantShared()
			f.wantServersAdded("dock", "harbor")
			if len(f.config().Accounts) != 2 {
				t.Errorf("the accounts are %+v; want B among them", f.config().Accounts)
			}
		})
	}
}

func TestAccountsAdd_AnInterruptLeavesTheEntryAsItWas(t *testing.T) {
	f := usedAccount(t)
	config := f.read("../loadline/config.json")

	got := f.runIn(interruptedAfter(t, 0), strings.NewReader(""), "add", "b", "--purpose", "Research", "--yes")

	mustEqual(t, "stderr", got.stderr, "loadline: interrupted\n"+
		"loadline: the account's folder is set up, but its entry in "+f.configFile()+" is not changed yet."+goesOn)
	if got.code != 1 || f.read("../loadline/config.json") != config {
		t.Errorf("add = %d, and the config is\n%s\nwant 1, and\n%s", got.code, f.read("../loadline/config.json"), config)
	}
}

func TestAccountsRemove_AnInterruptBeginsNothingMore(t *testing.T) {
	all := strings.Count(newAccountsFixture(t).removalSteps(), "\n")
	for _, done := range []int{0, 1, 3, all - 1, all} {
		t.Run(fmt.Sprintf("after %d steps", done), func(t *testing.T) {
			f := usedAccount(t)
			before, config := f.tree(), f.read("../loadline/config.json")
			t.Run("interrupted", func(t *testing.T) {
				got := f.runIn(interruptedAfter(t, done), strings.NewReader(""), "remove", "b", "--yes")

				state := "the account is not taken apart yet, and " + f.configFile() + " is as it was."
				if done == all {
					state = "the account shares nothing any more, but is still entered in " + f.configFile() + "."
				}
				mustEqual(t, "stderr", got.stderr, "loadline: interrupted\nloadline: "+state+goesOn)
				if got.code != 1 {
					t.Errorf("remove = %d; want 1", got.code)
				}
				wantLacks(t, "stdout", got.stdout, "left ", "Delete")
			})
			if f.read("../loadline/config.json") != config {
				t.Error("the config was written, after the interrupt")
			}

			got := f.mustRun("remove", "b")
			wantHas(t, "stdout", got.stdout, f.configRemoved(), f.leftLine())
			f.wantHome(f.detachedFrom(before))
		})
	}
}
