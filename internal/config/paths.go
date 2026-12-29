package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fsperm"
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

// ConfigInDataDir reports whether the config file sits inside the data
// directory, as it does under LOADLINE_HOME and by default on macOS. A command
// that writes the config then touches the data directory itself.
func (p Paths) ConfigInDataDir() bool {
	name, err := filepath.Rel(p.DataDir, p.ConfigFile)
	return err == nil && filepath.IsLocal(name)
}

// DefaultPaths returns the paths for this platform and user. When
// LOADLINE_HOME is set, everything lives under that absolute directory
// instead. It creates nothing; callers create the directories they write to.
func DefaultPaths() (Paths, error) {
	if home := os.Getenv(homeEnv); home != "" {
		if err := requireAbs(homeEnv, home); err != nil {
			return Paths{}, err
		}
		dir, err := AbsDir(home)
		if err != nil {
			return Paths{}, fmt.Errorf("resolve %s %q: %w", homeEnv, home, err)
		}
		return layout(dir, dir), nil
	}

	dataDir, configDir, err := platformDirs()
	if err != nil {
		return Paths{}, err
	}
	if dataDir, err = AbsDir(dataDir); err == nil {
		configDir, err = AbsDir(configDir)
	}
	if err != nil {
		return Paths{}, fmt.Errorf("locate Loadline directories: %w", err)
	}
	return layout(dataDir, configDir), nil
}

// requireAbs refuses dir, which the environment variable envName holds, when
// it is relative: each command would look for it below the folder it runs in.
func requireAbs(envName, dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("%s must be an absolute path, got %q", envName, dir)
	}
	return nil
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
// value resolves against the working directory. pathkey.Key makes the key of
// the path that AbsDir returns, without a look at the disk: a link to the
// directory, its 8.3 name and its path after \\?\ each have a key of their own.
func ResolveConfigDir(envValue, home string) domain.ConfigDir {
	return domain.ConfigDir(pathkey.Key(absConfigDir(envValue, home)))
}

// SameConfigDir reports whether the keys a and b, as ResolveConfigDir makes
// them, lead to one folder: they are the same, or the folders are, by a link or
// an 8.3 name for instance. Folders that cannot be looked at are not the same.
//
// It is for whoever runs Claude Code. For any CLAUDE_CONFIG_DIR, that of its
// default folder too, Claude Code keeps its state in another file than without
// one, and doesn't know the user's MCP servers there.
func SameConfigDir(a, b domain.ConfigDir) bool {
	if a == b {
		return true
	}
	first, err := folderID(string(a))
	if err != nil {
		return false
	}
	second, err := folderID(string(b))
	return err == nil && first == second
}

// folderID returns the ID of the folder that path leads to. os.SameFile would
// not do: it compares half of the number that ReFS gives a file.
func folderID(path string) (fsperm.FileID, error) {
	final, err := finalPath(path)
	if err != nil {
		return fsperm.FileID{}, err
	}
	entry, err := fsperm.Inspect(final)
	return entry.ID, err
}

// absConfigDir returns dir as AbsDir does, or <home>/.claude when dir is empty.
func absConfigDir(dir, home string) string {
	if dir == "" {
		dir = filepath.Join(home, ".claude")
	}
	abs, err := AbsDir(dir)
	if err != nil {
		// The working directory is gone. The relative path still keys the
		// account consistently within this process.
		return filepath.Clean(dir)
	}
	return abs
}

// AbsDir returns dir absolute and clean, in a spelling that filepath.Abs leaves
// as it is. On Windows a path that ends in a blank names one folder, and
// another once a name is joined to it, so a folder that is checked and then
// used has to go through here first.
func AbsDir(dir string) (string, error) {
	// Windows drops the dots and blanks at the end of a path, but not those
	// before a slash that Abs then takes away, so they can come to the end
	// only now. Each round drops some, until there are none.
	for {
		abs, err := filepath.Abs(dir)
		if err != nil || abs == dir {
			return abs, err
		}
		dir = abs
	}
}
