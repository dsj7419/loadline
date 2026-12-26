package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
)

// The ingest token is created only by the hooks and the server of the
// installation that owns it. A read-only command that made one would make a
// data directory, and a token, for a server it may not own: the server
// already answering on the port here holds another installation's token, so
// status cannot read its usage and must leave the port, and the disk, as it
// found them.
func TestStatus_ReadsTheTokenAndNeverMakesOne(t *testing.T) {
	home := stopHome(t)
	fake := newFakeLoadline(t, ours(tokenFor(2)))
	writeConfigPort(t, home, fake.port)

	got := runStatus(t)

	if _, err := os.Stat(filepath.Join(home, "token")); !os.IsNotExist(err) {
		t.Errorf("status left a token file behind (Stat error %v); it must only read one", err)
	}
	if got.code != 1 || !strings.Contains(got.stderr, "another installation") {
		t.Errorf("status = %d, stderr %q; want 1 and that the server belongs to another installation", got.code, got.stderr)
	}
}

// open reads the token the same way, and starts no data directory of its own
// for a server another installation owns.
func TestOpen_ReadsTheTokenAndNeverMakesOne(t *testing.T) {
	home := stopHome(t)
	fake := newFakeLoadline(t, ours(tokenFor(2)))
	writeConfigPort(t, home, fake.port)
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}

	got := runOpen(t.Context(), cli.OpenOptions{Paths: paths, DefaultPort: cli.SealedPlatform.Port, Home: home, Exe: testExe})

	if _, err := os.Stat(filepath.Join(home, "token")); !os.IsNotExist(err) {
		t.Errorf("open left a token file behind (Stat error %v); it must only read one", err)
	}
	if got.code != 1 || !strings.Contains(got.stderr, "another installation") {
		t.Errorf("open = %d, stderr %q; want 1 and that the server belongs to another installation", got.code, got.stderr)
	}
}
