package cli_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// The commands read each settings file to show the changes, and one that
// another program is just saving cannot be read for a moment.
func TestEditingSettings_WaitsForSettingsItCannotReadYet(t *testing.T) {
	first, second, _ := twoConfigDirs(t, "uninstall")
	release := fspermtest.HoldAsRenaming(t, filepath.Join(second, "settings.json"))

	var got result
	synctest.Test(t, func(*testing.T) {
		time.AfterFunc(100*time.Millisecond, release)
		got = runIn(context.Background(), "uninstall", "--config-dir", first, "--config-dir", second, "--yes")
	})

	if got.code != 0 || !edited(t, "uninstall", second) {
		t.Errorf("uninstall = %d, stderr %q; want it to wait for the second settings", got.code, got.stderr)
	}
}

// A command that waits prints nothing, so people press Ctrl+C. It ends there,
// and what it says is true for what it has done by then.
func TestEditingSettings_AnInterruptEndsTheWait(t *testing.T) {
	const waited = ": interrupted while it waited for another program to let go of the file; nothing was written to it"
	for _, tc := range []struct {
		name string
		// second says that the second file is the one that is held.
		second bool
		// unreadable says that it cannot even be read.
		unreadable bool
		says       map[string]string // for each command, as inWords takes it
	}{
		{
			name: "to read the first", unreadable: true,
			says: map[string]string{
				"install":   "FIRST" + waited + ", so run the command again",
				"uninstall": "FIRST" + waited + ", so run the command again",
			},
		},
		{
			name: "to replace the first",
			says: map[string]string{
				"install":   "FIRST" + waited + "; the binary is in place; not changed: FIRST, SECOND; run the command again; SERVER",
				"uninstall": "FIRST" + waited + "; not changed: FIRST, SECOND; run the command again",
			},
		},
		{
			name: "to replace the second", second: true,
			says: map[string]string{
				"install":   "SECOND" + waited + "; the binary is in place; already changed: FIRST; not changed: SECOND; run the command again; SERVER",
				"uninstall": "SECOND" + waited + "; already changed: FIRST; not changed: SECOND; run the command again",
			},
		},
	} {
		for command, says := range tc.says {
			t.Run(command+" "+tc.name, func(t *testing.T) {
				first, second, port := twoConfigDirs(t, command)
				first, second = resolvedDir(t, first), resolvedDir(t, second)
				held := first
				if tc.second {
					held = second
				}
				path := filepath.Join(held, "settings.json")
				var release func()
				if tc.unreadable {
					release = fspermtest.HoldAsRenaming(t, path)
				} else {
					holder, err := os.Open(path)
					if err != nil {
						t.Fatal(err)
					}
					release = func() { _ = holder.Close() }
					t.Cleanup(release)
				}

				var got result
				var ended time.Duration
				synctest.Test(t, func(*testing.T) {
					ctx, interrupt := context.WithCancel(context.Background())
					defer interrupt()
					time.AfterFunc(250*time.Millisecond, interrupt)
					time.AfterFunc(time.Second, release)
					start := time.Now()
					got = runIn(ctx, command, "--config-dir", first, "--config-dir", second, "--yes")
					ended = time.Since(start)
					time.Sleep(2 * time.Second)
				})

				if want := inWords(says, first, second, port); got.code != 1 || got.stderr != want {
					t.Errorf("%s = %d, stderr:\n%s\nwant 1 and:\n%s", command, got.code, got.stderr, want)
				}
				if ended > 500*time.Millisecond {
					t.Errorf("%s ended after %v, want it to end soon after the interrupt at 250 ms", command, ended)
				}
				if got := edited(t, command, first); got != tc.second {
					t.Errorf("the first settings are changed: %t, want %t", got, tc.second)
				}
				if edited(t, command, second) {
					t.Error("the second settings are changed, after the interrupt")
				}
			})
		}
	}
}

// resolvedDir returns dir resolved to the real path the commands name, as
// Apply does when it replaces a file: EvalSymlinks, and the system's own
// answer (FinalPath) where EvalSymlinks cannot, as above a junction. A CI
// runner's temporary folder has a second spelling (a short 8.3 name) that a
// command's message carries but twoConfigDirs' path does not.
func resolvedDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		resolved, err = fsperm.FinalPath(dir)
	}
	if err != nil {
		t.Fatalf("resolve %s: %v", dir, err)
	}
	return resolved
}
