package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/doctor"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/termtext"
	"github.com/dsj7419/loadline/internal/wire"
)

// runDoctor checks the setup against the settings.json in each config dir
// and prints a line per check. It exits 1 when any check fails, and changes
// nothing.
func runDoctor(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	flags := console.NewFlagSet("doctor", stdio)
	var dirs configDirs
	addConfigDirFlag(flags, &dirs, "check")
	if code, ok := console.ParseFlags(flags, args, stdio); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return console.Fail(stdio, err)
	}
	files, err := settingsFiles(dirs)
	if err != nil {
		return console.Fail(stdio, claudeDirAdvice(err))
	}
	home := configHome()
	cfg, portGuessed, checks := doctorConfig(platform, paths, home)
	configBroken := len(checks) > 0
	for _, err := range cfg.FoldersListedTwice(home) {
		checks = append(checks, doctor.Check{Name: "config", Status: doctor.Warn, Detail: err.Error()})
	}
	// Without a working directory, no relative PATH entry can be resolved,
	// and the doctor only leaves out its warning about them.
	workDir, _ := os.Getwd()

	claude := claudecli.NewExec(cfg, home)
	checks = append(checks, doctor.Run(ctx, doctor.Deps{
		SettingsFiles:  files,
		InstallCommand: installCommand,
		Home:           home,
		OtherAccounts:  otherAccounts(cfg, home),
		Exe:            selfinstall.Path(paths.DataDir),
		Port:           cfg.Port,
		ConfigBroken:   configBroken,
		PortGuessed:    portGuessed,
		Shell:          statusLineShell,
		Version:        Version,
		Client:         serverclient.Client{BaseURL: wire.BaseURL(cfg.Port)},
		ClaudeVersion:  claude.PrintVersion,
		TokenFile:      paths.TokenFile,
		DataDir:        paths.DataDir,
		CheckDataDir: func(dir string) (string, error) {
			return datadir.Check(dir, platform.TrustFrom)
		},
		Holder: func() (serverlock.Holder, bool) {
			// A server on another port than a guessed one may well be on the
			// configured one.
			if portGuessed {
				return serverlock.Holder{}, false
			}
			return historyAt(paths.ServerLock).Recorded()
		},
		ReplacesBinary: sync.OnceValues(func() (bool, error) { return selfinstall.ReplacesInstalled(paths.DataDir) }),
		Getenv:         os.Getenv,
		IsFile:         isFile,
		WorkDir:        workDir,
		Now:            time.Now,
	})...)
	return printChecks(stdio, checks)
}

// otherAccounts returns the folders of the accounts that cfg lists besides
// Claude Code's default one, or none without a home directory to start from.
func otherAccounts(cfg config.Config, home string) []string {
	if home == "" {
		return nil
	}
	var folders []string
	usual := config.ResolveConfigDir("", home)
	for _, account := range cfg.Accounts {
		if !config.SameConfigDir(account.Dir(home), usual) {
			folders = append(folders, account.Folder(home))
		}
	}
	return folders
}

// doctorConfig loads the config file. A broken file must not hide
// the other findings, so it becomes a failed check and the rest are checked
// against what the hooks and the status line go on with. Many of those end in
// advice to run install, so this one says once that install refuses the file.
func doctorConfig(platform config.Platform, paths config.Paths, home string) (cfg config.Config, portGuessed bool, checks []doctor.Check) {
	cfg, portGuessed, err := platform.LoadOrDefaults(paths.ConfigFile, home)
	if err == nil {
		return cfg, false, nil
	}
	instead := "the defaults"
	if !portGuessed {
		instead = fmt.Sprintf("its port, %d, and the defaults for the rest", cfg.Port)
	}
	until := "until the config is put right, no server starts, loadline install and loadline token rotate fail, " +
		"and loadline stop needs --port; "
	if securingLetsLoad(paths, err) {
		until = ""
	}
	return cfg, portGuessed, []doctor.Check{{
		Name:   "config",
		Status: doctor.Fail,
		Detail: err.Error() + "; " + until + "the checks below use " + instead,
	}}
}

// printChecks prints each check as a line marked ✔, ! or ✖ and returns 1
// when any check failed.
func printChecks(stdio console.IO, checks []doctor.Check) int {
	var out strings.Builder
	code := console.ExitOK
	for _, c := range checks {
		if c.Status == doctor.Fail {
			code = console.ExitFailure
		}
		// Names and details hold file paths and what claude printed.
		_, _ = fmt.Fprintf(&out, "%s %s: %s\n", mark(c.Status), termtext.Cell(c.Name), termtext.Cell(c.Detail))
	}
	if console.PrintStdout(stdio, out.String()) != console.ExitOK {
		return console.ExitFailure
	}
	return code
}

func mark(l doctor.Level) string {
	switch l {
	case doctor.OK:
		return "✔"
	case doctor.Warn:
		return "!"
	default:
		return "✖"
	}
}
