package config

// Platform is the per-machine configuration main fixes and passes to every
// command: the default port the server listens on, where Loadline keeps its
// files and which folder the check of the data directory trusts. main is the
// single source of all three, so a command or test that is given no platform
// cannot reach the port a developer's own server listens on.
type Platform struct {
	// Port is the default port, used when the config file names none.
	Port int
	// Paths locates Loadline's files for this platform and user.
	Paths func() (Paths, error)
	// TrustFrom is a folder that the check of the data directory takes, with
	// every folder above it, as one that nobody else can move. It is empty in
	// Loadline itself, so that the check goes up to the volume root.
	TrustFrom string
}

// Defaults returns the configuration a command uses when no file overrides it,
// with the platform's default port in place of the unset one Defaults leaves.
func (p Platform) Defaults() Config {
	cfg := Defaults()
	cfg.Port = p.Port
	return cfg
}
