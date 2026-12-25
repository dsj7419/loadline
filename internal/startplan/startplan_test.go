package startplan_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/startplan"
)

// rooted puts a path that begins with a slash on drive D: on Windows, where
// it is not absolute without a drive.
func rooted(path string) string {
	if runtime.GOOS == "windows" {
		return "D:" + path
	}
	return path
}

var (
	home           = rooted("/home/example")
	workFolder     = filepath.Join(home, ".claude-Work")
	teamFolder     = filepath.Join(home, ".claude-team")
	sharedSettings = filepath.Join(home, ".claude", "settings.json")

	// Folders of each account's projects, and one of none.
	mainProject = rooted("/srv/notes")
	workProject = rooted("/srv/acme/harbor-api")
	teamProject = rooted("/srv/example/site")
	noProject   = rooted("/srv/scratch")
)

func accountMap() config.Config {
	cfg := config.Defaults()
	cfg.Accounts = []config.AccountSetting{
		{ConfigDir: "~/.claude", Label: "Main"},
		{ConfigDir: "~/.claude-Work", Label: "Work", Purpose: "Client work"},
		{ConfigDir: "~/.claude-team", Label: "Team"},
	}
	cfg.Projects = []config.ProjectSetting{
		{Path: rooted("/srv/notes/**"), Account: "Main"},
		{Path: rooted("/srv/acme/**"), Account: "Work"},
		{Path: rooted("/srv/example/**"), Account: "Team"},
	}
	return cfg
}

// startIn is the Input of a start in a folder with these paths, on a computer
// where every account has its folder.
func startIn(workDirs ...string) startplan.Input {
	return startplan.Input{
		WorkDirs:       workDirs,
		Args:           []string{"--model", "example", "fix the build"},
		Environ:        []string{"PATH=/usr/bin", "LANG=C"},
		Config:         accountMap(),
		Home:           home,
		Exists:         func(string) (bool, error) { return true, nil },
		SharedSettings: shared(sharedSettings),
	}
}

// shared is an Input's SharedSettings that finds path.
func shared(path string) func() (string, error) {
	return func() (string, error) { return path, nil }
}

func mustMake(t *testing.T, in startplan.Input) startplan.Plan {
	t.Helper()

	plan, err := startplan.Make(in)
	if err != nil {
		t.Fatalf("Make: %v", err)
	}
	return plan
}

func checkPlan(t *testing.T, got, want startplan.Plan) {
	t.Helper()

	if !slices.Equal(got.Args, want.Args) {
		t.Errorf("the arguments are %q, want %q", got.Args, want.Args)
	}
	if !slices.Equal(got.Env, want.Env) {
		t.Errorf("the environment is %q, want %q", got.Env, want.Env)
	}
	checkChoice(t, got, want.Account.Label, want.By)
}

// checkChoice checks which account of accountMap plan runs in, by its label,
// which is empty for none, and why.
func checkChoice(t *testing.T, plan startplan.Plan, label string, by startplan.Reason) {
	t.Helper()

	var want config.AccountSetting
	for _, account := range accountMap().Accounts {
		if account.Label == label {
			want = account
		}
	}
	if !reflect.DeepEqual(plan.Account, want) {
		t.Errorf("the account is %+v, want %+v", plan.Account, want)
	}
	if plan.By != by {
		t.Errorf("the reason is %d, want %d", plan.By, by)
	}
}

// checkRefused checks that Make refuses in with an error that wraps target,
// and returns the error's text.
func checkRefused(t *testing.T, in startplan.Input, target error) string {
	t.Helper()

	plan, err := startplan.Make(in)
	if !errors.Is(err, target) {
		t.Fatalf("Make: error %v, want one that wraps %q", err, target)
	}
	if !reflect.DeepEqual(plan, startplan.Plan{}) {
		t.Errorf("the plan beside the error is %+v, want none", plan)
	}
	return err.Error()
}

func TestMake_NoMatchRunsPlainClaude(t *testing.T) {
	here, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	mapsHere := accountMap()
	mapsHere.Projects = append(mapsHere.Projects, config.ProjectSetting{Path: here, Account: "Work"})

	for _, tt := range []struct {
		name     string
		workDirs []string
		cfg      config.Config
	}{
		{"a folder of no project", []string{noProject, rooted("/srv/link")}, accountMap()},
		{"no folder", nil, accountMap()},
		{"no absolute folder, in one of a project", []string{"", ".", "harbor-api"}, mapsHere},
		{"no config", []string{workProject}, config.Defaults()},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := startIn(tt.workDirs...)
			in.Config = tt.cfg
			in.Exists = func(path string) (bool, error) {
				t.Errorf("asked for the folder %s, though no account was chosen", path)
				return false, nil
			}
			in.Environ = []string{
				"CLAUDE_CONFIG_DIR=/srv/first", "LOADLINE_ACCOUNT=", "PATH=/usr/bin", "CLAUDE_CONFIG_DIR=/srv/second",
			}

			checkPlan(t, mustMake(t, in), startplan.Plan{
				Args: in.Args,
				Env:  []string{"CLAUDE_CONFIG_DIR=/srv/first", "PATH=/usr/bin"},
				By:   startplan.ByNothing,
			})
		})
	}
}

func TestMake_MappedAccountGetsItsFolderAndTheSharedSettings(t *testing.T) {
	in := startIn(workProject)
	in.Environ = []string{
		"CLAUDE_CONFIG_DIR=/srv/first", "PATH=/usr/bin", "LOADLINE_ACCOUNT=", "CLAUDE_CONFIG_DIR=/srv/second", "LANG=C",
	}
	var asked []string
	in.Exists = func(path string) (bool, error) {
		asked = append(asked, path)
		return true, nil
	}

	checkPlan(t, mustMake(t, in), startplan.Plan{
		Args:    append([]string{"--settings", sharedSettings}, in.Args...),
		Env:     []string{"PATH=/usr/bin", "LANG=C", "CLAUDE_CONFIG_DIR=" + workFolder},
		Account: config.AccountSetting{Label: "Work"},
		By:      startplan.ByProject,
	})
	if want := []string{workFolder}; !slices.Equal(asked, want) {
		t.Errorf("asked whether %q exist, want %q", asked, want)
	}
}

// Claude Code uses the default config dir when nothing names another, so its
// account needs neither the variable nor the settings file, which is its own.
func TestMake_DefaultAccountClearsTheConfigDir(t *testing.T) {
	spellings := []string{"~/.claude", filepath.Join(home, ".claude"), rooted("/home/example/x/../.claude/")}
	if runtime.GOOS == "windows" {
		spellings = append(spellings, `d:\HOME\example\.Claude`)
	}
	for _, configDir := range spellings {
		t.Run(configDir, func(t *testing.T) {
			in := startIn(mainProject)
			in.Config.Accounts[0].ConfigDir = configDir
			in.Environ = []string{"PATH=/usr/bin", "CLAUDE_CONFIG_DIR=" + workFolder, "LANG=C"}

			plan := mustMake(t, in)

			if !slices.Equal(plan.Args, in.Args) {
				t.Errorf("the arguments are %q, want %q", plan.Args, in.Args)
			}
			if want := []string{"PATH=/usr/bin", "LANG=C"}; !slices.Equal(plan.Env, want) {
				t.Errorf("the environment is %q, want %q", plan.Env, want)
			}
			if plan.Account.Label != "Main" || plan.By != startplan.ByProject {
				t.Errorf("the account is %q by %d, want Main by its project", plan.Account.Label, plan.By)
			}
		})
	}

	t.Run("listed after another account", func(t *testing.T) {
		in := startIn(mainProject)
		in.Environ = []string{"PATH=/usr/bin", "CLAUDE_CONFIG_DIR=" + workFolder}
		in.Config.Accounts[0], in.Config.Accounts[1] = in.Config.Accounts[1], in.Config.Accounts[0]

		checkPlan(t, mustMake(t, in), startplan.Plan{
			Args:    in.Args,
			Env:     []string{"PATH=/usr/bin"},
			Account: config.AccountSetting{Label: "Main"},
			By:      startplan.ByProject,
		})

		in.WorkDirs = []string{workProject}
		checkPlan(t, mustMake(t, in), startplan.Plan{
			Args:    append([]string{"--settings", sharedSettings}, in.Args...),
			Env:     []string{"PATH=/usr/bin", "CLAUDE_CONFIG_DIR=" + workFolder},
			Account: config.AccountSetting{Label: "Work"},
			By:      startplan.ByProject,
		})
	})

	t.Run("labeled Work, and another one Main", func(t *testing.T) {
		in := startIn(workProject)
		in.Environ = []string{"CLAUDE_CONFIG_DIR=" + teamFolder}
		in.Config.Accounts[0].Label, in.Config.Accounts[1].Label = "Work", "Main"

		if plan := mustMake(t, in); len(plan.Env) != 0 || !slices.Equal(plan.Args, in.Args) {
			t.Errorf("the plan for the default account is %q with %q, want no config dir and no settings", plan.Args, plan.Env)
		}

		in.WorkDirs = []string{mainProject}
		if plan, want := mustMake(t, in), []string{"CLAUDE_CONFIG_DIR=" + workFolder}; !slices.Equal(plan.Env, want) {
			t.Errorf("the environment for the other account is %q, want %q", plan.Env, want)
		}
	})
}

// Plain claude makes its default config dir when there is none.
func TestMake_DefaultAccountNeedsNoFolder(t *testing.T) {
	in := startIn(mainProject)
	in.Exists = func(string) (bool, error) { return false, nil }

	checkChoice(t, mustMake(t, in), "Main", startplan.ByProject)
}

func TestMake_TriesThePhysicalFolderFirst(t *testing.T) {
	for _, tt := range []struct{ physical, logical, want string }{
		{workProject, teamProject, "Work"},
		{teamProject, workProject, "Team"},
		{mainProject, workProject, "Main"},
		{workProject, mainProject, "Work"},
	} {
		t.Run(tt.physical+" by way of "+tt.logical, func(t *testing.T) {
			checkChoice(t, mustMake(t, startIn(tt.physical, tt.logical)), tt.want, startplan.ByProject)
		})
	}
}

func TestMake_FallsBackToTheLogicalFolder(t *testing.T) {
	checkChoice(t, mustMake(t, startIn(noProject, workProject)), "Work", startplan.ByProject)
}

func TestMake_OverrideWinsOverTheMap(t *testing.T) {
	t.Run("in another account's project", func(t *testing.T) {
		in := startIn(workProject)
		in.Environ = []string{"PATH=/usr/bin", "LOADLINE_ACCOUNT=Team", "CLAUDE_CONFIG_DIR=" + workFolder, "LANG=C"}

		checkPlan(t, mustMake(t, in), startplan.Plan{
			Args:    append([]string{"--settings", sharedSettings}, in.Args...),
			Env:     []string{"PATH=/usr/bin", "LANG=C", "CLAUDE_CONFIG_DIR=" + teamFolder},
			Account: config.AccountSetting{Label: "Team"},
			By:      startplan.ByOverride,
		})
	})
	t.Run("the default account", func(t *testing.T) {
		in := startIn(workProject)
		in.Environ = []string{"LOADLINE_ACCOUNT=Main", "CLAUDE_CONFIG_DIR=" + workFolder, "PATH=/usr/bin"}

		checkPlan(t, mustMake(t, in), startplan.Plan{
			Args:    in.Args,
			Env:     []string{"PATH=/usr/bin"},
			Account: config.AccountSetting{Label: "Main"},
			By:      startplan.ByOverride,
		})
	})
	t.Run("in a folder of no project", func(t *testing.T) {
		in := startIn(noProject)
		in.Environ = []string{"LOADLINE_ACCOUNT=Work"}

		checkChoice(t, mustMake(t, in), "Work", startplan.ByOverride)
	})
	t.Run("in its own project", func(t *testing.T) {
		in := startIn(workProject)
		in.Environ = []string{"LOADLINE_ACCOUNT=Work"}

		checkChoice(t, mustMake(t, in), "Work", startplan.ByOverride)
	})
}

// The variable names an account as a project's account does: letter case and
// the spaces around the label are no part of it.
func TestMake_OverrideIgnoresCase(t *testing.T) {
	for _, label := range []string{"Team", "team", "tEAM", " Team", "team ", "\t Team \u00a0"} {
		in := startIn(workProject)
		in.Environ = []string{"LOADLINE_ACCOUNT=" + label}

		plan := mustMake(t, in)

		if plan.Account.Label != "Team" || plan.By != startplan.ByOverride {
			t.Errorf("LOADLINE_ACCOUNT=%q chose %q by %d, want Team by the variable", label, plan.Account.Label, plan.By)
		}
	}
}

func TestMake_EmptyOverrideIsUnset(t *testing.T) {
	for _, value := range []string{"", " ", " \t ", "\u00a0\u3000"} {
		in := startIn(workProject)
		in.Environ = []string{"PATH=/usr/bin", "LOADLINE_ACCOUNT=" + value}

		plan := mustMake(t, in)

		if plan.Account.Label != "Work" || plan.By != startplan.ByProject {
			t.Errorf("LOADLINE_ACCOUNT=%q chose %q by %d, want Work by its project", value, plan.Account.Label, plan.By)
		}
		if want := []string{"PATH=/usr/bin", "CLAUDE_CONFIG_DIR=" + workFolder}; !slices.Equal(plan.Env, want) {
			t.Errorf("LOADLINE_ACCOUNT=%q: the environment is %q, want %q", value, plan.Env, want)
		}
	}
}

func TestMake_FirstOverrideEntryCounts(t *testing.T) {
	for _, tt := range []struct {
		name    string
		environ []string
		foldEnv bool
		want    string
		by      startplan.Reason
	}{
		{"a label before another", []string{"LOADLINE_ACCOUNT=Team", "loadline_account=Main"}, true, "Team", startplan.ByOverride},
		{"a blank before a label", []string{"LOADLINE_ACCOUNT=", "Loadline_Account=Team"}, true, "Work", startplan.ByProject},
		{"spaces before a label", []string{"Loadline_Account= ", "LOADLINE_ACCOUNT=Team"}, true, "Work", startplan.ByProject},
		{"a blank before a label in one spelling", []string{"LOADLINE_ACCOUNT=", "LOADLINE_ACCOUNT=Team"}, false, "Work", startplan.ByProject},
		{"another variable before it", []string{"Loadline_Account=", "LOADLINE_ACCOUNT=Team"}, false, "Team", startplan.ByOverride},
		{"the name alone before it", []string{"LOADLINE_ACCOUNT", "LOADLINE_ACCOUNT=Team"}, true, "Team", startplan.ByOverride},
		{"only a name that looks like it", []string{"LOADL\u0130NE_ACCOUNT=Team"}, true, "Work", startplan.ByProject},
		{"a blank that looks like it before it", []string{"LOADL\u0130NE_ACCOUNT=", "LOADLINE_ACCOUNT=Team"}, true, "Team", startplan.ByOverride},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := startIn(workProject)
			in.Environ, in.FoldEnv = tt.environ, tt.foldEnv

			checkChoice(t, mustMake(t, in), tt.want, tt.by)
		})
	}
}

func TestMake_AValueMayHoldAnEqualsSign(t *testing.T) {
	in := startIn(workProject)
	in.Config.Accounts[2].Label = "a=b"
	in.Config.Projects[2].Account = "a=b"
	in.Environ = []string{"LOADLINE_ACCOUNT=a=b", "CLAUDE_CONFIG_DIR=/srv/a=b", "OPTIONS=x=1", "OPTIONS=x=2"}

	plan := mustMake(t, in)

	if plan.Account.Label != "a=b" || plan.By != startplan.ByOverride {
		t.Errorf("chose %q by %d, want a=b by the variable", plan.Account.Label, plan.By)
	}
	if want := []string{"OPTIONS=x=1", "CLAUDE_CONFIG_DIR=" + teamFolder}; !slices.Equal(plan.Env, want) {
		t.Errorf("the environment is %q, want %q", plan.Env, want)
	}
}

func TestMake_UnknownOverrideIsAnError(t *testing.T) {
	const correct = "; set it to the label of an account in config.json (accounts[].label), or unset it to let the folder decide"
	for _, tt := range []struct {
		name, label string
		cfg         config.Config
		want        string
	}{
		{
			"a label of no account", "Nope", accountMap(),
			`LOADLINE_ACCOUNT "Nope" names no account; the accounts with labels are "Main", "Work", "Team"` + correct,
		},
		{
			"no accounts", "Work", config.Defaults(),
			`LOADLINE_ACCOUNT "Work" names no account; the accounts with labels are none` + correct +
				`; to name the default account, add {"configDir": "~/.claude", "label": "Main"} to accounts`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := startIn(workProject)
			in.Config = tt.cfg
			in.Environ = []string{"LOADLINE_ACCOUNT=" + tt.label}

			if got := checkRefused(t, in, startplan.ErrUnknownAccount); got != tt.want {
				t.Errorf("the error is\n%s\nwant\n%s", got, tt.want)
			}
		})
	}

	// Characters that show as nothing, but are no spaces.
	for _, label := range []string{"\u200b", "\u200d", " \u200c "} {
		in := startIn(workProject)
		in.Environ = []string{"LOADLINE_ACCOUNT=" + label}

		checkRefused(t, in, startplan.ErrUnknownAccount)
	}
}

func TestMake_AmbiguousOverrideIsAnError(t *testing.T) {
	in := startIn(workProject)
	in.Config.Accounts[2].Label = "work"
	in.Config.Projects = nil
	in.Environ = []string{"LOADLINE_ACCOUNT=WORK"}

	const want = `LOADLINE_ACCOUNT "WORK" names more than one account: accounts[1] "Work", accounts[2] "work"; ` +
		"give each a label of its own in config.json"
	if got := checkRefused(t, in, startplan.ErrAmbiguousAccount); got != want {
		t.Errorf("the error is\n%s\nwant\n%s", got, want)
	}
}

// Claude Code would make the folder, and start signed out in it. The account
// of another path of the working folder does not take its place.
func TestMake_MissingFolderIsAnError(t *testing.T) {
	missing := func(folder string) func(string) (bool, error) {
		return func(path string) (bool, error) { return path != folder, nil }
	}
	const correct = "].configDir in config.json, or create the folder if the account is new"

	t.Run("by project", func(t *testing.T) {
		in := startIn(workProject, teamProject)
		in.Exists = missing(workFolder)

		want := `account "Work" has no folder at ` + workFolder + "; correct accounts[1" + correct
		if got := checkRefused(t, in, startplan.ErrMissingFolder); got != want {
			t.Errorf("the error is\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("a label with a joiner", func(t *testing.T) {
		const label = "\U0001f469\u200d\U0001f4bb \"Work\""
		in := startIn(workProject)
		in.Config.Accounts[1].Label, in.Config.Projects[1].Account = label, label
		in.Exists = missing(workFolder)

		want := "account \"\U0001f469\u200d\U0001f4bb \\\"Work\\\"\" has no folder at " + workFolder + "; correct accounts[1" + correct
		if got := checkRefused(t, in, startplan.ErrMissingFolder); got != want {
			t.Errorf("the error is\n%s\nwant\n%s", got, want)
		}
	})
	t.Run("by the variable", func(t *testing.T) {
		in := startIn(workProject)
		in.Environ = []string{"LOADLINE_ACCOUNT=team"}
		in.Exists = missing(teamFolder)

		want := `account "Team" has no folder at ` + teamFolder + "; correct accounts[2" + correct
		if got := checkRefused(t, in, startplan.ErrMissingFolder); got != want {
			t.Errorf("the error is\n%s\nwant\n%s", got, want)
		}
	})
}

// The folder may be there, so to make it is no advice.
func TestMake_AFolderOutOfReachIsAnError(t *testing.T) {
	in := startIn(workProject, teamProject)
	denied := errors.New("open " + workFolder + ": access denied")
	in.Exists = func(string) (bool, error) { return false, denied }

	const want = `cannot look at the folder of account "Work": %v; give yourself access to it, or correct accounts[1].configDir in config.json`
	if got := checkRefused(t, in, denied); got != fmt.Sprintf(want, denied) {
		t.Errorf("the error is\n%s\nwant\n%s", got, fmt.Sprintf(want, denied))
	}
}

func TestMake_BrokenMapIsAnError(t *testing.T) {
	in := startIn(noProject)
	in.Config.Projects[1].Account = "Nope"

	plan, err := startplan.Make(in)

	if err == nil || !strings.Contains(err.Error(), `config.json: projects[1].account "Nope" names no account`) {
		t.Errorf("Make: error %v, want one that names projects[1].account in config.json", err)
	}
	if !reflect.DeepEqual(plan, startplan.Plan{}) {
		t.Errorf("the plan beside the error is %+v, want none", plan)
	}

	in.Environ = []string{"LOADLINE_ACCOUNT=Team"}
	checkChoice(t, mustMake(t, in), "Team", startplan.ByOverride)
}

// The default account has its settings anyway, and so has a claude that no
// account was chosen for. A fault there is no reason to refuse them.
func TestMake_AsksForTheSharedSettingsOnlyToAddThem(t *testing.T) {
	broken := errors.New("made-up fault of the settings")
	for _, tc := range []struct {
		dir  string
		want error
	}{{mainProject, nil}, {noProject, nil}, {workProject, broken}} {
		in := startIn(tc.dir)
		in.SharedSettings = func() (string, error) { return "", broken }

		plan, err := startplan.Make(in)

		if !errors.Is(err, tc.want) || (tc.want != nil && !reflect.DeepEqual(plan, startplan.Plan{})) {
			t.Errorf("in %s, Make = %+v, %v; want the error %v", tc.dir, plan, err, tc.want)
		}
	}
}

func TestMake_NoSharedSettingsLeavesTheFlagOut(t *testing.T) {
	in := startIn(workProject)
	in.SharedSettings = shared("")

	checkPlan(t, mustMake(t, in), startplan.Plan{
		Args:    in.Args,
		Env:     []string{"PATH=/usr/bin", "LANG=C", "CLAUDE_CONFIG_DIR=" + workFolder},
		Account: config.AccountSetting{Label: "Work"},
		By:      startplan.ByProject,
	})
}

func TestMake_FoldsVariableNamesOnlyWhenTold(t *testing.T) {
	in := startIn(workProject)
	in.Environ = []string{"Claude_Config_Dir=/srv/first", "Path=/usr/bin", "Loadline_Account=Team", "claude_config_dir=/srv/second"}

	in.FoldEnv = true
	checkPlan(t, mustMake(t, in), startplan.Plan{
		Args:    append([]string{"--settings", sharedSettings}, in.Args...),
		Env:     []string{"Path=/usr/bin", "CLAUDE_CONFIG_DIR=" + teamFolder},
		Account: config.AccountSetting{Label: "Team"},
		By:      startplan.ByOverride,
	})

	in.FoldEnv = false
	checkPlan(t, mustMake(t, in), startplan.Plan{
		Args:    append([]string{"--settings", sharedSettings}, in.Args...),
		Env:     append(slices.Clone(in.Environ), "CLAUDE_CONFIG_DIR="+workFolder),
		Account: config.AccountSetting{Label: "Work"},
		By:      startplan.ByProject,
	})
}

// Git Bash can pass on one variable in two spellings, of which Windows gives a
// program the first.
func TestMake_KeepsTheFirstEntryOfEachName(t *testing.T) {
	environ := []string{
		"ANTHROPIC_API_KEY=first", "Path=/first", "CLAUDE_CONFIG_DIR=/srv/first", "NOVALUE", "EMPTY=",
		`=C:=C:\x`, `=D:=D:\y`, "Anthropic_Api_Key=second", "Claude_Config_Dir=/srv/second", "PATH=/second",
		"NOVALUE", "novalue=set", "Empty=second", "Path=/third", "CLAUDE_CONFIG_DIR",
	}
	for _, tt := range []struct {
		name    string
		environ []string
		foldEnv bool
		want    []string
	}{
		{"letter case ignored", environ, true, []string{
			"ANTHROPIC_API_KEY=first", "Path=/first", "CLAUDE_CONFIG_DIR=/srv/first", "NOVALUE", "EMPTY=",
			`=C:=C:\x`, `=D:=D:\y`, "NOVALUE", "novalue=set", "CLAUDE_CONFIG_DIR",
		}},
		{"letter case counts", environ, false, []string{
			"ANTHROPIC_API_KEY=first", "Path=/first", "CLAUDE_CONFIG_DIR=/srv/first", "NOVALUE", "EMPTY=",
			`=C:=C:\x`, `=D:=D:\y`, "Anthropic_Api_Key=second", "Claude_Config_Dir=/srv/second", "PATH=/second",
			"NOVALUE", "novalue=set", "Empty=second", "CLAUDE_CONFIG_DIR",
		}},
		// os/exec compares names in lower case, in which the Kelvin sign is a k
		// and the two small sigmas differ.
		{
			"letters that share one lower case or one capital",
			[]string{"PROBE_\u212a=first", "probe_k=second", "A\u03c2=first", "a\u03c3=second"},
			true,
			[]string{"PROBE_\u212a=first", "A\u03c2=first", "a\u03c3=second"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := startIn(noProject)
			in.Environ, in.FoldEnv = tt.environ, tt.foldEnv

			if got := mustMake(t, in).Env; !slices.Equal(got, tt.want) {
				t.Errorf("the environment is\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

// The lower case of İ (U+0130) is an i, so os/exec takes a name with it for
// ours and could pass it on instead. Windows keeps the two apart.
func TestMake_LeavesOutNamesThatOnlyLookLikeOurs(t *testing.T) {
	const configDir, override = "CLAUDE_CONF\u0130G_DIR", "loadl\u0130ne_account"
	for _, tt := range []struct {
		name, workDir string
		environ       []string
		foldEnv       bool
		want          []string
	}{
		{"before ours", noProject, []string{configDir + "=/srv/other", "Claude_Config_Dir=/srv/first", "PATH=x"}, true, []string{"Claude_Config_Dir=/srv/first", "PATH=x"}},
		{"after ours", noProject, []string{"CLAUDE_CONFIG_DIR=/srv/first", "PATH=x", configDir + "=/srv/other"}, true, []string{"CLAUDE_CONFIG_DIR=/srv/first", "PATH=x"}},
		{"without ours", noProject, []string{configDir + "=/srv/other", override + "=Team", "PATH=x"}, true, []string{"PATH=x"}},
		{"the default account", mainProject, []string{configDir + "=/srv/other", override + "=Team"}, true, nil},
		{"another account", workProject, []string{configDir + "=/srv/other", override + "=Team"}, true, []string{"CLAUDE_CONFIG_DIR=" + workFolder}},
		{"letter case counts", noProject, []string{configDir + "=/srv/other", override + "=Team"}, false, []string{configDir + "=/srv/other", override + "=Team"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			in := startIn(tt.workDir)
			in.Environ, in.FoldEnv = tt.environ, tt.foldEnv

			if got := mustMake(t, in).Env; !slices.Equal(got, tt.want) {
				t.Errorf("the environment is %+q, want %+q", got, tt.want)
			}
		})
	}
}

// os/exec keeps the last entry of a name, so it must find no more than one.
func TestMake_LeavesOsExecNothingToDrop(t *testing.T) {
	for _, workDir := range []string{noProject, mainProject, workProject} {
		in := startIn(workDir)
		in.FoldEnv = runtime.GOOS == "windows"
		in.Environ = []string{
			"SYSTEMROOT=/first", "CLAUDE_CONFIG_DIR=/srv/first", "ANTHROPIC_API_KEY=first", "CLAUDE_CONFIG_DIR=/srv/second",
			"Claude_Config_Dir=/srv/third", "CLAUDE_CONF\u0130G_DIR=/srv/other", "Anthropic_Api_Key=second", "ANTHROPIC_API_KEY=third", "SystemRoot=/second",
		}

		plan := mustMake(t, in)

		if got := (&exec.Cmd{Env: plan.Env}).Environ(); !slices.Equal(got, plan.Env) {
			t.Errorf("in %s os/exec runs a program with %q, want the plan's %q", workDir, got, plan.Env)
		}
	}
}

// cmd.exe keeps the working folder of each drive in a variable whose name
// begins with an equals sign.
func TestMake_KeepsDriveEntries(t *testing.T) {
	for _, workDir := range []string{noProject, mainProject, workProject} {
		in := startIn(workDir)
		in.FoldEnv = true
		in.Environ = []string{`=C:=C:\x`, `=D:=D:\work`, "=ExitCode=00000000"}

		plan := mustMake(t, in)

		if kept := plan.Env[:min(len(in.Environ), len(plan.Env))]; !slices.Equal(kept, in.Environ) {
			t.Errorf("in %s the environment is %q, want it to begin with %q", workDir, plan.Env, in.Environ)
		}
	}
}

func TestMake_KeepsVariablesWithSimilarNames(t *testing.T) {
	in := startIn(mainProject)
	in.FoldEnv = true
	in.Environ = []string{
		"CLAUDE_CONFIG_DIR_OLD=/srv/first", "MY_CLAUDE_CONFIG_DIR=/srv/second", "CLAUDE_CONFIG=x",
		"LOADLINE_ACCOUNTS=Team", "LOADLINE_HOME=/srv/loadline", "NOTE=LOADLINE_ACCOUNT=Team", "EMPTY=", "NOVALUE",
	}

	if plan := mustMake(t, in); !slices.Equal(plan.Env, in.Environ) {
		t.Errorf("the environment is %q, want %q", plan.Env, in.Environ)
	}
}

// os/exec runs a program whose environment is nil in that of this process,
// OverrideVar included.
func TestMake_EmptyEnvironmentIsNotNil(t *testing.T) {
	for _, environ := range [][]string{nil, {"LOADLINE_ACCOUNT="}} {
		in := startIn(noProject)
		in.Environ = environ

		if plan := mustMake(t, in); plan.Env == nil || len(plan.Env) != 0 {
			t.Errorf("from %q the environment is %#v, want an empty one that is not nil", environ, plan.Env)
		}
	}
}

func TestMake_PassesArgumentsUntouched(t *testing.T) {
	typed := []string{"--settings", "--", "-h", "", "LOADLINE_ACCOUNT=Main", `a"b`, "é", "", "--settings", "x.json", ""}
	for _, tt := range []struct {
		name, workDir string
		before        []string // what comes before the user's arguments
	}{
		{"no account", noProject, nil},
		{"the default account", mainProject, nil},
		{"another account", workProject, []string{"--settings", sharedSettings}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			for _, args := range [][]string{typed, {""}, {"--"}, nil} {
				in := startIn(tt.workDir)
				in.Args = args

				plan := mustMake(t, in)

				if want := slices.Concat(tt.before, args); !slices.Equal(plan.Args, want) {
					t.Errorf("the arguments are %q, want %q", plan.Args, want)
				}
			}
		})
	}
}

// The caller still holds the arguments and the environment it passed, and may
// add to those it got.
func TestMake_LeavesItsInputAsItIs(t *testing.T) {
	for _, workDir := range []string{noProject, mainProject, workProject} {
		t.Run(workDir, func(t *testing.T) {
			args := []string{"-p", "hello", "spare", "spare", "spare"}
			environ := []string{"CLAUDE_CONFIG_DIR=/srv/first", "PATH=/usr/bin", "LOADLINE_ACCOUNT=", "LANG=C", "spare", "spare"}
			argsBefore, environBefore := slices.Clone(args), slices.Clone(environ)
			in := startIn(workDir)
			in.Args, in.Environ = args[:2], environ[:4]

			plan := mustMake(t, in)
			_ = append(plan.Args, "added")
			_ = append(plan.Env, "ADDED=1")

			if !slices.Equal(args, argsBefore) {
				t.Errorf("the array behind the arguments is now %q, want %q", args, argsBefore)
			}
			if !slices.Equal(environ, environBefore) {
				t.Errorf("the array behind the environment is now %q, want %q", environ, environBefore)
			}
		})
	}
}
