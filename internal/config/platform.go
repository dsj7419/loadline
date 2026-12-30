package config

// Platform is the per-machine configuration main fixes and passes to every
// command: the default port the server listens on, where Loadline keeps its
// files and which folder the check of the data directory trusts. main is the
// single source of all three, so a command or test that is given no platform
// cannot reach the port a developer's own server listens on.
type Platform struct {
	// Port is the default port, used when the config file gives none.
	Port int
	// Paths locates Loadline's files for this platform and user.
	Paths func() (Paths, error)
	// TrustFrom is a folder that the check of the data directory takes, with
	// every folder above it, as one that nobody else can move. It is empty in
	// Loadline itself, so that the check goes up to the volume root.
	TrustFrom string
}

// Load reads the config file at path as the package's Load does, and fills in
// the platform's port when the file names none.
func (p Platform) Load(path, home string) (Config, error) {
	cfg, err := Load(path, home)
	if err != nil {
		return Config{}, err
	}
	if cfg.Port == 0 {
		cfg.Port = p.Port
	}
	return cfg, nil
}

// LoadOrDefaults reads the config as Load does. Beside an error it gives the
// defaults with the port that the file names all the same: a broken config file
// must not cost Claude Code its hooks or its status line, which have to reach
// the server that runs there. portGuessed says that no port could be read from
// such a file, so that cfg has the platform's.
func (p Platform) LoadOrDefaults(path, home string) (cfg Config, portGuessed bool, err error) {
	cfg, port, err := load(path, home)
	if err != nil {
		cfg = Defaults()
		cfg.Port = port
		portGuessed = port == 0
	}
	if cfg.Port == 0 {
		cfg.Port = p.Port
	}
	return cfg, portGuessed, err
}
