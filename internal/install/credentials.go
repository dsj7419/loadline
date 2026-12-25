package install

// SharedCredentials returns what in settings, a Claude Code settings file, signs
// a session in whatever account it runs on.
func SharedCredentials([]byte) []string { return nil }

// SharedCredentialsWarning says what the credentials do that SharedCredentials
// found in the settings file path.
func SharedCredentialsWarning(string, []string) string { return "" }
