package cli

import (
	"os"

	"github.com/dsj7419/loadline/internal/config"
)

// loadServerConfig reads the config file the server and the commands share.
func loadServerConfig(platform config.Platform, paths config.Paths) (config.Config, error) {
	return platform.Load(paths.ConfigFile, configHome())
}

// configHome returns the user's home directory, for loading the config file.
// Without a home directory, Load refuses only a config that names a folder
// from home, and says so.
func configHome() string {
	home, _ := os.UserHomeDir()
	return home
}
