package fspermtest_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

func TestJunction_LeadsToTheTarget(t *testing.T) {
	link, target := filepath.Join(t.TempDir(), "link"), t.TempDir()
	tokenIn(t, target)

	fspermtest.Junction(t, link, target)

	assertLeadsTo(t, link, target)
}

// tokenIn puts a file into folder, which it makes where it is missing.
func tokenIn(t *testing.T, folder string) {
	t.Helper()
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "token"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// assertLeadsTo fails unless link holds target, a folder tokenIn filled, and
// opens it.
func assertLeadsTo(t *testing.T, link, target string) {
	t.Helper()
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Errorf("the junction leads to %q, %v; want %q", got, err, target)
	}
	if data, err := os.ReadFile(filepath.Join(link, "token")); err != nil || string(data) != "x" {
		t.Errorf("read through the junction = %q, %v; want the target's file", data, err)
	}
}

// Each of these names is an ordinary one to Windows, but says something else on
// a command line.
func TestJunction_TakesEveryPathAsItIs(t *testing.T) {
	for name, folder := range map[string]string{
		"a comma":                  "harbor,api",
		"a space and an ampersand": "harbor & api",
		"an ampersand":             "harbor&api",
		"a percent sign":           "100% harbor",
		"a variable":               "harbor%TEMP%api",
		"a caret":                  "harbor^api",
		"an equals sign":           "harbor=api",
		"a semicolon":              "harbor;api",
	} {
		t.Run(name, func(t *testing.T) {
			top := filepath.Join(t.TempDir(), folder)
			link, target := filepath.Join(top, "link"), filepath.Join(top, "target")
			tokenIn(t, target)

			fspermtest.Junction(t, link, target)

			assertLeadsTo(t, link, target)
		})
	}
}

// A junction holds the whole path of its target, as the system follows it, so
// each spelling that opens the folder has to become that path.
func TestJunction_TargetSpelledAnotherWay(t *testing.T) {
	top := t.TempDir()
	target := filepath.Join(top, "target")
	blank := target + " "
	tokenIn(t, target)
	tokenIn(t, `\\?\`+blank)
	t.Cleanup(func() { _ = os.RemoveAll(`\\?\` + blank) })
	t.Chdir(top)

	for name, tc := range map[string]struct{ spelled, leadsTo string }{
		"a relative path":      {"target", target},
		"forward slashes":      {filepath.ToSlash(target), target},
		"the long-path prefix": {`\\?\` + target, target},
		// Only the prefix keeps the blank: without it, target is what opens.
		"the long-path prefix and a blank at the end": {`\\?\` + blank, blank},
	} {
		t.Run(name, func(t *testing.T) {
			link := filepath.Join(t.TempDir(), "link")

			fspermtest.Junction(t, link, tc.spelled)

			assertLeadsTo(t, link, tc.leadsTo)
		})
	}
}

// An indexer or a virus scanner may open a new folder at once.
func TestJunction_WhileAnotherProgramHasTheFolderOpen(t *testing.T) {
	link, target := filepath.Join(t.TempDir(), "link"), t.TempDir()
	tokenIn(t, target)

	fspermtest.JunctionSetBy(t, link, target, func(path string, buf []byte) error {
		name, err := windows.UTF16PtrFromString(path)
		if err != nil {
			return err
		}
		folder, err := windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err != nil {
			return err
		}
		defer func() { _ = windows.CloseHandle(folder) }()
		return fspermtest.SetReparsePoint(path, buf)
	})

	assertLeadsTo(t, link, target)
}

// Nothing stays behind, whether the folder became a junction or not, and what
// the junction leads to is left alone.
func TestJunction_GoesWhenTheTestEnds(t *testing.T) {
	t.Setenv("CI", "")
	top := t.TempDir()
	target := filepath.Join(top, "target")
	tokenIn(t, target)

	for name, tt := range map[string]struct {
		set  func(path string, buf []byte) error
		want outcome
	}{
		"made":    {fspermtest.SetReparsePoint, outcome{}},
		"skipped": {func(string, []byte) error { return windows.ERROR_INVALID_FUNCTION }, outcome{skipped: true}},
		"refused": {func(string, []byte) error { return windows.ERROR_ACCESS_DENIED }, outcome{failed: true}},
	} {
		link := filepath.Join(top, name)
		t.Run(name, func(t *testing.T) {
			got := outcomeOf(t, func(tb testing.TB) {
				tb.Helper()
				fspermtest.JunctionSetBy(tb, link, target, tt.set)
			})
			if got != tt.want || modeOf(t, link) == "nothing" {
				t.Errorf("%+v, with %s there; want %+v and the link or its folder", got, modeOf(t, link), tt.want)
			}
		})
		if after := modeOf(t, link); after != "nothing" {
			t.Errorf("%s: %s is still there after the test", name, after)
		}
	}
	if data, err := os.ReadFile(filepath.Join(target, "token")); err != nil || string(data) != "x" {
		t.Errorf("the target's file = %q, %v; want it kept", data, err)
	}
}

// A test that is skipped takes its check away without a word. Any user may make
// a junction, so what keeps one from being made is the test's own mistake, and
// fails it, in CI and everywhere else.
func TestJunction_FailsTheTestWhenItCannotBeMade(t *testing.T) {
	for name, paths := range map[string]struct{ link, target string }{
		"a file has the link's name":         {link: "file", target: "folder"},
		"a folder has the link's name":       {link: "empty folder", target: "folder"},
		"the link's folder is not there":     {link: `missing\link`, target: "folder"},
		"the target is not there":            {link: "link", target: "missing"},
		"the target is a file and no folder": {link: "link", target: "file"},
	} {
		for _, ci := range []string{"true", ""} {
			t.Run(name+", CI="+ci, func(t *testing.T) {
				t.Setenv("CI", ci)
				top := t.TempDir()
				for _, folder := range []string{"folder", "empty folder"} {
					if err := os.Mkdir(filepath.Join(top, folder), 0o700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(top, "file"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				link := filepath.Join(top, paths.link)
				before := modeOf(t, link)

				got := outcomeOf(t, func(tb testing.TB) {
					tb.Helper()
					fspermtest.Junction(tb, link, filepath.Join(top, paths.target))
				})

				if want := (outcome{failed: true}); got != want {
					t.Errorf("a junction that cannot be made: %+v, want %+v", got, want)
				}
				if after := modeOf(t, link); after != before {
					t.Errorf("%s is %s now, want it left as %s", link, after, before)
				}
			})
		}
	}
}

// A junction leads to a folder on a drive of this computer alone. Where the
// target's name says that it is on a share, no server is asked for it.
func TestJunction_FailsTheTestForATargetWithoutADriveLetter(t *testing.T) {
	for name, target := range map[string]string{
		"a device path":                     `\\.\` + t.TempDir(),
		"a share":                           `\\server.example\share\folder`,
		"a share with the long-path prefix": `\\?\UNC\server.example\share\folder`,
	} {
		t.Run(name, func(t *testing.T) {
			link := filepath.Join(t.TempDir(), "link")

			got := outcomeOf(t, func(tb testing.TB) {
				tb.Helper()
				fspermtest.Junction(tb, link, target)
			})

			if want := (outcome{failed: true}); got != want {
				t.Errorf("a junction to %s: %+v, want %+v", target, got, want)
			}
			if after := modeOf(t, link); after != "nothing" {
				t.Errorf("%s is %s now, want nothing made", link, after)
			}
		})
	}
}

// Only a volume that can hold no junction at all, as one with FAT or exFAT,
// gives a test nothing to do. It says so with ERROR_INVALID_FUNCTION.
func TestJunction_SkipsOnlyOnAVolumeWithoutJunctions(t *testing.T) {
	t.Setenv("CI", "")
	for name, tt := range map[string]struct {
		refusal error
		want    outcome
	}{
		"no junctions there":         {windows.ERROR_INVALID_FUNCTION, outcome{skipped: true}},
		"access denied":              {windows.ERROR_ACCESS_DENIED, outcome{failed: true}},
		"a folder that is not empty": {windows.ERROR_DIR_NOT_EMPTY, outcome{failed: true}},
		"a malformed reparse point":  {windows.ERROR_INVALID_REPARSE_DATA, outcome{failed: true}},
	} {
		t.Run(name, func(t *testing.T) {
			link, target := filepath.Join(t.TempDir(), "link"), t.TempDir()

			got := outcomeOf(t, func(tb testing.TB) {
				tb.Helper()
				fspermtest.JunctionSetBy(tb, link, target, func(string, []byte) error { return tt.refusal })
			})

			if got != tt.want {
				t.Errorf("a volume that says %q: %+v, want %+v", tt.refusal, got, tt.want)
			}
		})
	}
}

// modeOf says what path itself is, a link not followed.
func modeOf(t *testing.T, path string) string {
	t.Helper()
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "nothing"
	}
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().String()
}

// outcome is how a helper ended the test it was given.
type outcome struct{ failed, skipped bool }

// stopped is a test whose end is recorded rather than reported.
type stopped struct {
	testing.TB
	outcome outcome
}

func (s *stopped) Fatalf(string, ...any) {
	s.outcome.failed = true
	runtime.Goexit()
}

func (s *stopped) Skipf(string, ...any) {
	s.outcome.skipped = true
	runtime.Goexit()
}

// outcomeOf runs helper on a goroutine of its own, which is what a test that
// ends early gives up.
func outcomeOf(t *testing.T, helper func(testing.TB)) outcome {
	t.Helper()
	s := &stopped{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		helper(s)
	}()
	<-done
	return s.outcome
}
