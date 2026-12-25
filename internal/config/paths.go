package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/pathkey"
)

const (
	// appDirName is the directory Loadline owns inside each platform
	// location.
	appDirName = "loadline"
	// homeEnv relocates every Loadline file under one directory. Tests and
	// end-to-end runs use it to stay clear of the real user directories.
	homeEnv = "LOADLINE_HOME"
)

// Paths are the files and directories Loadline reads and writes.
type Paths struct {
	// DataDir holds Loadline's state.
	DataDir string
	// ConfigFile is the optional user configuration file.
	ConfigFile string
	// TokenFile holds the ingest token shared by the server and the hooks.
	TokenFile string
	// SpoolDir holds events the hooks could not deliver to the server.
	SpoolDir string
	// DBFile is the SQLite database.
	DBFile string
	// BrowserProfileDir is the browser profile the dashboard's app window
	// opens in, apart from the user's own browsing, which keeps the
	// dashboard's sign-in cookie. It is in the data directory, so that it is
	// as private as the rest of Loadline's state.
	BrowserProfileDir string
	// ServerLock is the file a server holds locked while the history is
	// open, so that no other server opens it meanwhile.
	ServerLock string
}

// DefaultPaths returns the paths for this platform and user. When
// LOADLINE_HOME is set, everything lives under that absolute directory
// instead. It creates nothing; callers create the directories they write to.
func DefaultPaths() (Paths, error) {
	if home := os.Getenv(homeEnv); home != "" {
		if !filepath.IsAbs(home) {
			return Paths{}, fmt.Errorf("%s must be an absolute path, got %q", homeEnv, home)
		}
		home = filepath.Clean(home)
		return layout(home, home), nil
	}

	dataDir, configDir, err := platformDirs()
	if err != nil {
		return Paths{}, err
	}
	return layout(dataDir, configDir), nil
}

func layout(dataDir, configDir string) Paths {
	return Paths{
		DataDir:           dataDir,
		ConfigFile:        filepath.Join(configDir, "config.json"),
		TokenFile:         filepath.Join(dataDir, "token"),
		SpoolDir:          filepath.Join(dataDir, "spool"),
		DBFile:            filepath.Join(dataDir, "loadline.db"),
		BrowserProfileDir: filepath.Join(dataDir, "browser"),
		ServerLock:        filepath.Join(dataDir, "server.lock"),
	}
}

// ResolveConfigDir turns the value of CLAUDE_CONFIG_DIR into the key that
// identifies an account. An empty value means Claude Code's default,
// <home>/.claude. Like Claude Code, it does not expand "~", so a relative
// value resolves against the working directory. pathkey.Key makes the key, so
// that every spelling of one directory maps to the same one.
func ResolveConfigDir(envValue, home string) domain.ConfigDir {
	return domain.ConfigDir(pathkey.Key(absConfigDir(envValue, home)))
}

// absConfigDir returns dir absolute and clean, or <home>/.claude when dir is
// empty. What it returns it leaves as it is when given it again.
func absConfigDir(dir, home string) string {
	if dir == "" {
		dir = filepath.Join(home, ".claude")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		// The working directory is gone. The relative path still keys the
		// account consistently within this process.
		return filepath.Clean(dir)
	}
	// Windows drops the dots and blanks at the end of a path, but not those
	// before a slash that Abs then takes away, so they can come to the end
	// only now. Each round drops some, until there are none.
	for {
		again, err := filepath.Abs(abs)
		if err != nil || again == abs {
			return abs
		}
		abs = again
	}
}
