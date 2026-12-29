package accountsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// An editor can have the account's settings open just then, and a program that
// saves them can keep others from reading them.
func TestApply_WaitsForSettingsThatAProgramHasOpen(t *testing.T) {
	const was = `{"cleanupPeriodDays": 30}`
	for name, hold := range map[string]func(t *testing.T, path string) (release func()){
		"to read them": func(t *testing.T, path string) func() {
			t.Helper()
			holder, err := os.Open(filepath.Clean(path))
			if err != nil {
				t.Fatal(err)
			}
			release := func() { _ = holder.Close() }
			t.Cleanup(release)
			return release
		},
		"to save them": func(t *testing.T, path string) func() {
			t.Helper()
			return fspermtest.HoldAsRenaming(t, path)
		},
	} {
		for _, interrupted := range []bool{false, true} {
			says, want := "", `{"cleanupPeriodDays": 365}`
			if interrupted {
				says, want = " until an interrupt", was
			}
			t.Run(name+says, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), settingsName)
				fileAt(t, path, was)
				release := hold(t, path)

				var err error
				var took time.Duration
				synctest.Test(t, func(*testing.T) {
					ctx, interrupt := context.WithCancel(context.Background())
					defer interrupt()
					if interrupted {
						time.AfterFunc(150*time.Millisecond, interrupt)
					}
					time.AfterFunc(600*time.Millisecond, release)
					start := time.Now()
					_, err = Apply(ctx, []Step{{Op: KeepDays, Path: path, Content: []byte("365")}})
					took = time.Since(start)
					time.Sleep(time.Second)
				})

				if errors.Is(err, fileedit.ErrInterrupted) != interrupted || !interrupted && err != nil {
					t.Errorf("Apply = %v; want that it was interrupted: %t", err, interrupted)
				}
				if interrupted && took > 300*time.Millisecond {
					t.Errorf("Apply ended after %v; want it to end soon after the interrupt at 150 ms", took)
				}
				if got := filetest.Tree(t, filepath.Dir(path))[settingsName]; got != filetest.FileOf(want) {
					t.Errorf("the settings are %q; want %q", got, filetest.FileOf(want))
				}
			})
		}
	}
}
