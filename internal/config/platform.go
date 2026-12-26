package config

// Platform is the per-machine configuration main fixes and passes to every
// command: the default port the server listens on and where Loadline keeps its
// files. main is the single source of both, so a command or test that is given
// no platform cannot reach the port a developer's own server listens on.
type Platform struct {
	// Port is the default port, used when the config file names none.
	Port int
	// Paths locates Loadline's files for this platform and user.
	Paths func() (Paths, error)
}

// Defaults returns the configuration a command uses when no file overrides it,
// with the platform's default port in place of the unset one Defaults leaves.
func (p Platform) Defaults() Config {
	cfg := Defaults()
	cfg.Port = p.Port
	return cfg
}
