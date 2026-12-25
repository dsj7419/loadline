package startplan_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/startplan"
)

// FuzzMake checks what holds for every plan: the user's arguments come last
// and whole, only a label in the override chooses by it, the environment names
// one config dir at the most and no override, and of every other variable it
// holds the first entry.
func FuzzMake(f *testing.F) {
	const separator = "\x00" // no argument and no variable can hold it
	for _, seed := range []struct {
		physical, logical string
		args, environ     []string
		sharedSettings    string
		foldEnv, exists   bool
	}{
		{noProject, "", nil, []string{"CLAUDE_CONFIG_DIR=/srv/first", "Path=x", "Claude_Config_Dir=/srv/second", "PATH=y"}, sharedSettings, true, true},
		{noProject, "", nil, []string{"LOADLINE_ACCOUNT=", "Loadline_Account=Work", `=C:=C:\x`, `=D:=D:\y`}, sharedSettings, true, true},
		{noProject, "", nil, []string{"CLAUDE_CONF\u0130G_DIR=x", "CLAUDE_CONFIG_DIR=y", "LOADL\u0130NE_ACCOUNT=Work"}, sharedSettings, true, true},
		{noProject, workProject, []string{"-p", "", "--"}, []string{"CLAUDE_CONFIG_DIR=/srv/first", "PATH=/usr/bin"}, sharedSettings, false, true},
		{workProject, "", []string{"--settings", "x.json"}, []string{"Claude_Config_Dir=x", "CLAUDE_CONFIG_DIR=y"}, "", true, true},
		{teamProject, "", nil, []string{"LOADLINE_ACCOUNT=main", `=C:=C:\x`}, sharedSettings, true, false},
		{noProject, "", nil, []string{"LOADLINE_ACCOUNT= ", "loadline_account=Work"}, sharedSettings, false, true},
		{noProject, "", nil, []string{"LOADLINE_ACCOUNT", "CLAUDE_CONFIG_DIR", "", "="}, sharedSettings, true, true},
		{noProject, "", nil, []string{"LOADLINE_ACCOUNT=Twin"}, sharedSettings, false, true},
		{noProject, "", nil, []string{"LOADLINE_ACCOUNT=Nope"}, sharedSettings, false, true},
		{workProject, "", nil, nil, sharedSettings, false, false},
	} {
		f.Add(seed.physical, seed.logical, strings.Join(seed.args, separator), strings.Join(seed.environ, separator),
			seed.sharedSettings, seed.foldEnv, seed.exists)
	}

	cfg := accountMap()
	cfg.Accounts = append(
		cfg.Accounts,
		config.AccountSetting{ConfigDir: "~/.claude-c", Label: "Twin"},
		config.AccountSetting{ConfigDir: "~/.claude-d", Label: "twin"},
		config.AccountSetting{ConfigDir: "~/.claude-e"},
	)

	f.Fuzz(func(t *testing.T, physical, logical, args, environ, sharedSettings string, foldEnv, exists bool) {
		in := startplan.Input{
			WorkDirs:       []string{physical, logical},
			Args:           strings.Split(args, separator),
			Environ:        strings.Split(environ, separator),
			Config:         cfg,
			Home:           home,
			Exists:         func(string) (bool, error) { return exists, nil },
			SharedSettings: shared(sharedSettings),
			FoldEnv:        foldEnv,
		}
		argsBefore, environBefore := slices.Clone(in.Args), slices.Clone(in.Environ)

		plan, err := startplan.Make(in)

		if !slices.Equal(in.Args, argsBefore) || !slices.Equal(in.Environ, environBefore) {
			t.Errorf("Make changed its input to %q and %q, from %q and %q", in.Args, in.Environ, argsBefore, environBefore)
		}
		if err != nil {
			refusals := []error{startplan.ErrUnknownAccount, startplan.ErrAmbiguousAccount, startplan.ErrMissingFolder}
			if !slices.ContainsFunc(refusals, func(target error) bool { return errors.Is(err, target) }) {
				t.Errorf("Make: %v, which wraps none of the package's errors", err)
			}
			if !reflect.DeepEqual(plan, startplan.Plan{}) {
				t.Errorf("the plan beside the error %v is %+v, want none", err, plan)
			}
			return
		}

		_, label, _ := strings.Cut(strings.Join(firstRead(in.Environ, startplan.OverrideVar, foldEnv), ""), "=")
		if hasLabel := strings.TrimSpace(label) != ""; hasLabel != (plan.By == startplan.ByOverride) {
			t.Errorf("the override is %q, but the reason is %d", label, plan.By)
		}
		var wantArgs, wantConfigDirs []string
		switch {
		case plan.By == startplan.ByNothing:
			wantConfigDirs = firstRead(in.Environ, startplan.ConfigDirVar, foldEnv)
		case plan.Account.Label != "Main":
			wantConfigDirs = []string{"CLAUDE_CONFIG_DIR=" + plan.Account.Folder(home)}
			if sharedSettings != "" {
				wantArgs = []string{"--settings", sharedSettings}
			}
		}
		own := slices.ContainsFunc(in.Args, func(arg string) bool {
			name, _, _ := strings.Cut(arg, "=")
			return name == "--settings"
		})
		if replaced := plan.Replaced != ""; replaced != (own && wantArgs != nil) || replaced && plan.Replaced != sharedSettings {
			t.Errorf("the shared settings that the user's replace are %q, with the arguments %q", plan.Replaced, plan.Args)
		}
		if want := slices.Concat(wantArgs, in.Args); !slices.Equal(plan.Args, want) {
			t.Errorf("the arguments are %q, want %q", plan.Args, want)
		}
		got := entriesOf(plan.Env, startplan.ConfigDirVar, foldEnv)
		if len(got) > 1 {
			t.Errorf("the environment names %d config dirs: %q", len(got), got)
		}
		if !slices.Equal(got, wantConfigDirs) {
			t.Errorf("the environment names the config dirs %q, want %q", got, wantConfigDirs)
		}
		if got := entriesOf(plan.Env, startplan.OverrideVar, foldEnv); len(got) > 0 {
			t.Errorf("the environment still holds %q", got)
		}
		if got, want := otherEntries(plan.Env, foldEnv), otherEntries(firstEntries(in.Environ, foldEnv), foldEnv); !slices.Equal(got, want) {
			t.Errorf("the rest of the environment is %q, want %q", got, want)
		}
	})
}

// firstRead returns the entry of environ that the system gives a program for
// variable, whose name has ASCII letters alone, or nothing when there is none.
func firstRead(environ []string, variable string, foldEnv bool) []string {
	for _, entry := range environ {
		name, _, hasValue := strings.Cut(entry, "=")
		if hasValue && len(name) == len(variable) && (name == variable || foldEnv && strings.EqualFold(name, variable)) {
			return []string{entry}
		}
	}
	return nil
}

// entriesOf returns the entries of environ that os/exec takes to set variable.
func entriesOf(environ []string, variable string, foldEnv bool) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool { return !sets(entry, variable, foldEnv) })
}

// otherEntries returns the entries of environ that os/exec takes to set neither
// variable Make may change.
func otherEntries(environ []string, foldEnv bool) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		return sets(entry, startplan.ConfigDirVar, foldEnv) || sets(entry, startplan.OverrideVar, foldEnv)
	})
}

// firstEntries returns the entries of environ without those that os/exec takes
// to set a variable an earlier one sets.
func firstEntries(environ []string, foldEnv bool) []string {
	var first []string
	for i, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if name == "" || !sets(entry, name, foldEnv) || len(entriesOf(environ[:i], name, foldEnv)) == 0 {
			first = append(first, entry)
		}
	}
	return first
}

// sets reports whether os/exec takes entry to give variable a value, if only
// an empty one. On Windows it compares names in lower case.
func sets(entry, variable string, foldEnv bool) bool {
	name, _, hasValue := strings.Cut(entry, "=")
	if foldEnv {
		name, variable = strings.ToLower(name), strings.ToLower(variable)
	}
	return hasValue && name == variable
}
