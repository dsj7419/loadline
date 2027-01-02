package cli_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/relay"
	"github.com/dsj7419/loadline/internal/waittest"
)

// With LOADLINE_HOME, as on macOS, the config file is in the data directory,
// and so is the backup that an edit of it leaves there. A hook still makes the
// token, install and the server still start, and doctor finds nothing amiss.
func TestCommands_GoOnBesideABackupOfTheConfigFile(t *testing.T) {
	t.Setenv("LOADLINE_HOME", t.TempDir())
	f := daemontest.New(t, cli.SealedPlatform, cli.Version)
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	f.Paths = paths
	f.WriteConfig(fmt.Sprintf(`{"port":%d,"claudePath":%q}`, f.Port, writeClaude(t, "2.1.330 (Claude Code)")))
	f.Clock = clocktest.New(time.Now().Add(-time.Hour))
	held, err := fileedit.ReadWhenFree(t.Context(), paths.ConfigFile)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := held.Apply(t.Context(), append(bytes.Clone(held.Content), '\n'), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(paths.ConfigFile, f.Home)
	if err != nil {
		t.Fatal(err)
	}
	starts := &spawner{}
	env := relay.Env{Getenv: func(string) string { return "" }, Home: f.Home, Now: time.Now, Exe: testExe, Spawn: starts.spawn}
	dir := t.TempDir()

	if code := relay.RunHook(t.Context(), strings.NewReader(`{"session_id":"s1","hook_event_name":"SessionStart"}`), env, paths, cfg); code != 0 {
		t.Errorf("hook = %d, want 0", code)
	}
	if _, err := os.Stat(paths.TokenFile); err != nil {
		t.Errorf("the hook made no token: %v", err)
	}
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	f.Start()
	waittest.For(t, "the server to take the hook's event", func() bool { return len(filetest.Names(t, paths.SpoolDir)) == 0 })
	if got, want := run(t, "doctor", "--config-dir", dir), "✔ data directory: "+paths.DataDir+"\n"; !strings.Contains(got.stdout, want) {
		t.Errorf("doctor printed\n%s\nwant %q in it", got.stdout, want)
	}
	if left := filetest.Names(t, paths.DataDir); !slices.Contains(left, filepath.Base(backup)) {
		t.Errorf("the data directory holds %q, want the backup %s left there", left, filepath.Base(backup))
	}
}
