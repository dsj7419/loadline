package cli

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/doctor"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/install"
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
	if code, ok := console.ParseFlags(flags, args); !ok {
		return code
	}

	paths, err := platform.Paths()
	if err != nil {
		return console.Fail(stdio, err)
	}
	files, err := settingsFiles(dirs)
	if err != nil {
		return console.Fail(stdio, err)
	}
	home := configHome()
	cfg, checks := doctorConfig(platform, paths.ConfigFile, home)
	configLoaded := len(checks) == 0
	// Without a working directory, no relative PATH entry can be resolved,
	// and the doctor only leaves out its warning about them.
	workDir, _ := os.Getwd()

	claude := claudecli.NewExec(cfg, home)
	checks = append(checks, doctor.Run(ctx, doctor.Deps{
		SettingsFiles: files,
		Home:          home,
		OtherAccounts: otherAccounts(cfg, home),
		Exe:           install.InstalledPath(paths.DataDir),
		Port:          cfg.Port,
		PortGuessed:   !configLoaded,
		Shell:         statusLineShell,
		Version:       Version,
		Client:        forward.Client{BaseURL: wire.BaseURL(cfg.Port)},
		ClaudeVersion: func(ctx context.Context) (string, error) {
			out, err := claude.Run(ctx, claude.DefaultDir, "--version")
			return string(out), err
		},
		TokenFile: paths.TokenFile,
		DataDir:   paths.DataDir,
		CheckDataDir: func(dir string) (string, error) {
			return datadir.Check(dir, platform.TrustFrom)
		},
		Holder: func() (serverlock.Holder, bool) {
			// Without the config, the port checked is a guess: a server on
			// another may well be on the configured one.
			if !configLoaded {
				return serverlock.Holder{}, false
			}
			return historyAt(paths.ServerLock).Recorded()
		},
		ReplacesBinary: func() bool { return replacesBinary(paths.DataDir) },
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

// replacesBinary reports whether install, run from this binary, would replace
// the one installed in dataDir. When that cannot be read, install fails and
// replaces nothing.
func replacesBinary(dataDir string) bool {
	src, err := os.Executable()
	if err != nil {
		return false
	}
	changes, err := install.PlanSelfInstall(src, dataDir)
	return err == nil && install.HasEdits(changes)
}

// doctorConfig loads the config file at path. A broken file must not hide
// the other findings, so it becomes a failed check and the rest are checked
// against the defaults, which Loadline uses once the file is gone.
func doctorConfig(platform config.Platform, path, home string) (config.Config, []doctor.Check) {
	cfg, err := loadConfig(platform.Port, path, home)
	if err != nil {
		return platform.Defaults(), []doctor.Check{{
			Name:   "config",
			Status: doctor.Fail,
			Detail: err.Error() + "; the checks below use the defaults",
		}}
	}
	return cfg, nil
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
