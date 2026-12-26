package cli

import (
	"os"

	"github.com/dsj7419/loadline/internal/config"
)

// loadConfig reads the config file at path and fills defaultPort, the port the
// platform supplies, when the file names none. Every command takes its port
// from the platform it was given and never a port baked into the code.
func loadConfig(defaultPort int, path, home string) (config.Config, error) {
	cfg, err := config.Load(path, home)
	if err != nil {
		return config.Config{}, err
	}
	if cfg.Port == 0 {
		cfg.Port = defaultPort
	}
	return cfg, nil
}

// configOrDefaults reads the config, or gives the platform's defaults when it
// cannot: a broken config file must not cost Claude Code its hooks or status
// line, nor the doctor its other checks.
func configOrDefaults(platform config.Platform, path, home string) config.Config {
	cfg, err := loadConfig(platform.Port, path, home)
	if err != nil {
		return platform.Defaults()
	}
	return cfg
}

// loadServerConfig reads the config file the server and the commands share.
func loadServerConfig(platform config.Platform, paths config.Paths) (config.Config, error) {
	return loadConfig(platform.Port, paths.ConfigFile, configHome())
}

// configHome returns the user's home directory, for loading the config file.
// Without a home directory, Load refuses only a config that names a folder
// from home, and says so.
func configHome() string {
	home, _ := os.UserHomeDir()
	return home
}
