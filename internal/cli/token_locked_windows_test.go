package cli_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/porttest"
)

// A locked data directory — one os.Stat answers "access denied" for, not
// "not found" — is secured before rotate reads the token in it. SecureIfPresent
// treats it as present, where the old stat gate skipped it and then failed to
// read the token.
func TestTokenRotate_SecuresALockedDataDirectoryBeforeReadingIt(t *testing.T) {
	cli.SetElevated(t, false)
	home := stopHome(t)
	writeTokenFile(t, home)
	dir := t.TempDir()
	writeSettings(t, dir, headerSettings())
	writeConfigPort(t, home, porttest.Free(t))
	noStarts(t)
	fspermtest.LockOut(t, home)

	got := run(t, "token", "rotate", "--config-dir", dir)

	if got.code != 0 {
		t.Fatalf("token rotate on a locked data directory = %d\nstdout %s\nstderr %s", got.code, got.stdout, got.stderr)
	}
	if newTok := readTokenFile(t, home); newTok == oldHeaderToken || !is64Hex(newTok) {
		t.Errorf("token file holds %q, want a new token after rotate secured the directory", newTok)
	}
}
