//go:build !windows

package claudecli

import (
	"os"
	"path/filepath"
	"testing"
)

// writeShim writes a stand-in for a claude launcher script on PATH. It prints
// the arguments it received and CLAUDE_CONFIG_DIR.
func writeShim(t *testing.T, dir string) string {
	t.Helper()

	path := filepath.Join(dir, "claude")
	script := "#!/bin/sh\necho \"args=$* dir=$CLAUDE_CONFIG_DIR\"\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatalf("write shim: %v", err)
	}
	return path
}

// writeHelperShim makes a script claude in dir, which runs the test binary in the
// given helper mode with its own arguments, and returns its path. It does not
// replace itself by that, so the program is a child of the script.
func writeHelperShim(t *testing.T, dir, mode string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperExeEnv, exe)
	t.Setenv(helperModeEnv, mode)
	path := filepath.Join(dir, "claude")
	script := "#!/bin/sh\n\"$" + helperExeEnv + "\" \"$@\"\nexit $?\n"
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatalf("write shim: %v", err)
	}
	return path
}
