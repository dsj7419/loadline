package launch

// OpenBrowser lets the tests wait until a browser they started has been
// reaped, so that none ends with Open's reaper still waiting for it.
func OpenBrowser(url string, b Browser) (reaped <-chan struct{}, err error) {
	return openBrowser(url, b)
}

// InstalledAt finds each browser named in paths, and no other.
func InstalledAt(paths map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		path, ok := paths[name]
		return path, ok
	}
}
