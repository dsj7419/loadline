//go:build !windows

package datadir_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/skiptest"
)

func TestSecure_RefusesAFolderOthersCanWriteWithoutTheStickyBit(t *testing.T) {
	top := t.TempDir()
	shared := filepath.Join(top, "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}

	err := secured(filepath.Join(shared, "loadline"), top)

	want := shared + " lets group and others rename the folders in it (mode 0777, without the sticky bit), " +
		"and with it replace the binary every hook runs; set LOADLINE_HOME to a folder in your user profile, " +
		"or take that right away with chmod go-w '" + shared + "'"
	if err == nil || err.Error() != want {
		t.Errorf("Secure = %v;\nwant it refused with %s", err, want)
	}
}

func TestSecure_CreatesTheDataDirectoryWithMode0700(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")

	if err := secured(home, filepath.Dir(home)); err != nil {
		t.Fatalf("Secure: %v", err)
	}

	info, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("mode = %#o, want 0700", got)
	}
}

func TestSecure_RefusesASymlinkAmongLoadlinesFiles(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(home, "token")
	if err := os.Symlink(filepath.Join(t.TempDir(), "theirs"), token); err != nil {
		t.Fatal(err)
	}

	err := secured(home, filepath.Dir(home))

	if err == nil || !strings.Contains(err.Error(), token+" is a link") {
		t.Errorf("Secure = %v, want it refused, naming %s as a link", err, token)
	}
}

func TestSecure_RefusesASymlinkNamedLikeAFileBeingWritten(t *testing.T) {
	for _, name := range []string{".token-1234", configTemporary, configBackup} {
		for kind, target := range map[string]string{"a folder": t.TempDir(), "a file": put(t, t.TempDir(), "theirs", "x")} {
			t.Run(name+" to "+kind, func(t *testing.T) {
				home := filepath.Join(t.TempDir(), "loadline")
				if err := os.Mkdir(home, 0o700); err != nil {
					t.Fatal(err)
				}
				link := filepath.Join(home, name)
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}

				err := secured(home, filepath.Dir(home))

				if err == nil || !strings.Contains(err.Error(), link+" is a link") {
					t.Errorf("Secure = %v, want it refused, naming %s as a link", err, link)
				}
			})
		}
	}
}

func TestSecure_RefusesAPipeNamedLikeABackupOfTheConfigFile(t *testing.T) {
	for _, name := range []string{configBackup, configTemporary} {
		t.Run(name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "loadline")
			if err := os.Mkdir(home, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(filepath.Join(home, name), 0o600); err != nil {
				t.Fatal(err)
			}

			err := secured(home, filepath.Dir(home))

			if want := home + " holds " + name + ", which is not Loadline's"; err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("Secure = %v, want it refused, starting %q", err, want)
			}
		})
	}
}

// Making it private would change the mode of the folder it leads to, but
// Loadline's files would then be wherever the link points next.
func TestSecure_RefusesADataDirectoryThatIsASymlink(t *testing.T) {
	target := t.TempDir()
	home := filepath.Join(t.TempDir(), "loadline")
	if err := os.Symlink(target, home); err != nil {
		t.Fatal(err)
	}

	err := secured(home, filepath.Dir(home))

	if want := home + " is a link to " + target; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("Secure = %v, want it refused, starting %q", err, want)
	}
}

func TestCheck_SaysWhyInstallWouldRefuseADataDirectoryNotMadeYet(t *testing.T) {
	top := t.TempDir()
	shared := filepath.Join(top, "shared")
	if err := os.Mkdir(shared, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0o777); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(shared, "apps", "loadline")
	refused := secured(home, top)
	if refused == nil {
		t.Fatalf("Secure(%s) succeeded, want it refused", home)
	}

	got, err := datadir.Check(home, top)

	if want := home + " does not exist yet, and loadline install would refuse to make it: " + refused.Error(); err != nil || got != want {
		t.Errorf("Check = %q, %v; want %q", got, err, want)
	}
}

// sharedFile returns a file that group and others may read, and a check that
// its mode is as it was.
func sharedFile(t *testing.T) (path string, unchanged func(*testing.T)) {
	t.Helper()
	const shared fs.FileMode = 0o644
	path = filepath.Join(t.TempDir(), "shared.txt")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, shared); err != nil {
		t.Fatal(err)
	}
	return path, func(t *testing.T) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != shared {
			t.Errorf("%s, outside the data directory, has mode %v; want %v as it was", path, info.Mode().Perm(), shared)
		}
	}
}

func TestSecure_RefusesAFileOfLoadlinesWithAnotherName(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")
	if err := os.MkdirAll(filepath.Join(home, "spool"), 0o700); err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(t.TempDir(), "shared.txt")
	if err := os.WriteFile(elsewhere, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	event := filepath.Join(home, "spool", "1-0000000b.json")
	if err := os.Link(elsewhere, event); err != nil {
		t.Fatal(err)
	}

	err := secured(home, filepath.Dir(home))

	if want := event + " has another name"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("Secure = %v, want it refused, starting %q", err, want)
	}
}

func TestSecure_TakesBackADataDirectoryWithNoOwnerPermissions(t *testing.T) {
	home := filepath.Join(t.TempDir(), "loadline")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(home, "token")
	if err := os.WriteFile(token, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fspermtest.LockOut(t, home)

	want := home + " keeps you out, though you can let yourself back in; run loadline install, which does that and makes it private"
	if got, err := datadir.Check(home, filepath.Dir(home)); err != nil || got != want {
		t.Errorf("Check = %q, %v; want %q", got, err, want)
	}
	if err := datadir.Verify(home, filepath.Dir(home)); err != nil {
		t.Errorf("Verify = %v, want nil: Secure lets the user back in before it judges the folder", err)
	}
	if err := secured(home, filepath.Dir(home)); err != nil {
		t.Fatalf("Secure: %v", err)
	}

	info, err := os.Stat(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o700 {
		t.Errorf("after Secure, the mode is %#o; want 0700", got)
	}
	if _, err := os.ReadFile(token); err != nil {
		t.Errorf("after Secure, the user cannot read the token: %v", err)
	}
}

// Each mode lacks another right of the owner's. A folder that can be listed but
// not passed through gives the names of what it holds and nothing else of it.
func TestSecure_TakesBackAFolderOfLoadlinesThatKeepsItsOwnerOut(t *testing.T) {
	for _, name := range []string{"bin", "spool"} {
		// seen says that the user sees what the folder holds, so that doctor
		// has nothing to say.
		for _, tt := range []struct {
			mode fs.FileMode
			seen bool
		}{{mode: 0}, {mode: 0o300}, {mode: 0o400}, {mode: 0o600}, {mode: 0o500, seen: true}} {
			t.Run(fmt.Sprintf("%s with mode %#o", name, tt.mode), func(t *testing.T) {
				home := filepath.Join(t.TempDir(), "loadline")
				folder := filepath.Join(home, name)
				if err := os.MkdirAll(folder, 0o700); err != nil {
					t.Fatal(err)
				}
				held := put(t, folder, "1-0000000b.json", "x")
				fspermtest.LockOut(t, folder)
				if err := os.Chmod(folder, tt.mode); err != nil {
					t.Fatal(err)
				}

				want := folder + " keeps you from seeing what it holds; run loadline install"
				if tt.seen {
					want = ""
				}
				if got, err := datadir.Check(home, filepath.Dir(home)); err != nil || got != want {
					t.Errorf("Check = %q, %v; want %q", got, err, want)
				}
				if err := datadir.Verify(home, filepath.Dir(home)); err != nil {
					t.Errorf("Verify = %v, want nil: Secure puts the folder right", err)
				}
				if !datadir.SecureLetsRead(folder, fs.ErrPermission) {
					t.Error("SecureLetsRead of the folder = false, want true")
				}
				if _, err := os.ReadFile(held); err != nil && !datadir.SecureLetsRead(held, err) {
					t.Errorf("SecureLetsRead of %v = false, want true", err)
				}
				if err := secured(home, filepath.Dir(home)); err != nil {
					t.Fatalf("Secure: %v", err)
				}

				if info, err := os.Stat(folder); err != nil || info.Mode().Perm() != 0o700 {
					t.Errorf("after Secure, the folder is %v (%v); want mode 0700", info, err)
				}
				if _, err := os.ReadFile(held); err != nil {
					t.Errorf("after Secure, the user cannot read what the folder holds: %v", err)
				}
				if got, err := datadir.Check(home, filepath.Dir(home)); err != nil || got != "" {
					t.Errorf("after Secure, Check = %q, %v; want nothing", got, err)
				}
			})
		}
	}
}

func TestSecureLetsRead_SaysWhatSecureDoes(t *testing.T) {
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "no mode keeps root out")
	}
	for name, tt := range map[string]struct {
		dir, file fs.FileMode
		want      bool
	}{
		"a directory that nobody may use":            {dir: 0, file: 0o600, want: true},
		"a file that nobody may read":                {dir: 0o700, file: 0, want: false},
		"a file nobody may read, in a shared folder": {dir: 0o755, file: 0, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "loadline")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "config.json")
			if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, tt.file); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, tt.dir); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
			assertSecureLetsRead(t, path, tt.want)
		})
	}
}
