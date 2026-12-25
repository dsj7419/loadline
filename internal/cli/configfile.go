package cli

import "github.com/dsj7419/loadline/internal/config"

// loadConfigFile reads the config file, and defaultConfig is the config used
// when it cannot be loaded. Every command takes its config from these two and
// nowhere else. Tests replace them: on the default port they would find the
// server of whoever runs them.
var (
	loadConfigFile = config.Load
	defaultConfig  = config.Defaults
)
