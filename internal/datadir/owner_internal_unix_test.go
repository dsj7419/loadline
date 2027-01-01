//go:build !windows

package datadir

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/vartest"
)

// Only its owner and root may change a folder's mode, and a test that is not
// root cannot make a folder of root's: TestIntegration_ tests in internal/cli do.
func TestVerify_RefusesAFolderOfLoadlinesWhoseModeTheUserMayNotChange(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.LockOut(t, bin)
	vartest.Set(t, &canChangeList, func(string) (bool, error) { return false, nil })
	vartest.Set(t, &ownerName, func(string) (string, error) { return "root", nil })

	err := Verify(home, filepath.Dir(home))

	want := bin + " does not let you both read and change who may use it, so Loadline cannot make sure it is private; it belongs to root: " +
		"have an administrator " + fsperm.ResetAdvice(bin) + ", which keeps what it holds; then run loadline install"
	if err == nil || err.Error() != want {
		t.Errorf("Verify = %v;\nwant %s", err, want)
	}
}

// A folder above is the user's own business, and may hold more than Loadline.
// It is never changed, and chmod u+x is offered only where it helps.
func TestSecure_NamesAFolderAboveThatKeepsTheUserOut(t *testing.T) {
	const ownFolder = "set LOADLINE_HOME to a folder of your own"
	for name, tt := range map[string]struct {
		// shut keeps the user from home, and returns the folder to be named.
		shut   func(t *testing.T, top, home string) string
		advice string
	}{
		"its own mode does": {
			shut: func(t *testing.T, top, _ string) string {
				t.Helper()
				above := filepath.Join(top, "above")
				fspermtest.LockOut(t, above)
				return above
			},
			advice: "let yourself pass through it with chmod u+x, or " + ownFolder,
		},
		"the mode of someone else's folder does": {
			shut: func(t *testing.T, top, _ string) string {
				t.Helper()
				above := filepath.Join(top, "above")
				fspermtest.LockOut(t, above)
				vartest.Set(t, &canChangeList, func(string) (bool, error) { return false, nil })
				return above
			},
			advice: ownFolder,
		},
		"no mode does": {
			shut: func(t *testing.T, _, home string) string {
				t.Helper()
				inspected := inspect
				vartest.Set(t, &inspect, func(path string) (fspath.Entry, error) {
					if path == home {
						return fspath.Entry{}, fmt.Errorf("read %s: %w", path, fs.ErrPermission)
					}
					return inspected(path)
				})
				return filepath.Dir(home)
			},
			advice: ownFolder,
		},
		"the mode of a folder that a link leads through does": {
			shut: func(t *testing.T, top, home string) string {
				t.Helper()
				apps := filepath.Dir(home)
				led := filepath.Join(top, "elsewhere", "apps")
				if err := os.Mkdir(filepath.Dir(led), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(apps, led); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(led, apps); err != nil {
					t.Fatal(err)
				}
				fspermtest.LockOut(t, filepath.Dir(led))
				return apps
			},
			advice: ownFolder,
		},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			home := filepath.Join(top, "above", "apps", "loadline")
			if err := os.MkdirAll(home, 0o700); err != nil {
				t.Fatal(err)
			}
			named := tt.shut(t, top, home)
			before, err := os.Lstat(named)
			if err != nil {
				t.Fatal(err)
			}

			_, secured := Secure(home, top)
			_, checked := Check(home, top)
			want := "; " + named + " keeps you out, and Loadline changes no folder above its data directory: " + tt.advice + ", then run loadline install"
			for by, err := range map[string]error{"Secure": secured, "Verify": Verify(home, top), "Check": checked} {
				if err == nil || !strings.HasSuffix(err.Error(), want) {
					t.Errorf("%s = %v;\nwant an error that ends in %s", by, err, want)
				}
			}

			if after, err := os.Lstat(named); err != nil || after.Mode() != before.Mode() {
				t.Errorf("%s is %v (%v), want it left at %v", named, after, err, before.Mode())
			}
		})
	}
}
