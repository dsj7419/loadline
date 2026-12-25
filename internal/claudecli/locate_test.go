package claudecli

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// noWorkDirVar is the variable that, set to anything, tells Windows, and
// os/exec with it, not to look for a program in the working folder before it
// looks on PATH.
const noWorkDirVar = "NoDefaultCurrentDirectoryInExePath"

// lookup is what the environment says of a program that is found in the
// working folder.
type lookup struct {
	name string
	// godebug is GODEBUG. With execerrdot=0, os/exec returns such a program
	// without an error.
	godebug string
	// skipWorkDir sets noWorkDirVar.
	skipWorkDir bool
}

var lookups = []lookup{
	{name: "by default"},
	{name: "with execerrdot=0", godebug: "execerrdot=0"},
	{name: "with the working folder skipped", skipWorkDir: true},
	{name: "with execerrdot=0 and the working folder skipped", godebug: "execerrdot=0", skipWorkDir: true},
}

// set gives the test l's environment, whatever the one it runs in says.
func (l lookup) set(t *testing.T) {
	t.Helper()
	t.Setenv("GODEBUG", l.godebug)
	// Any value counts, an empty one too, so the variable has to go. Setenv
	// comes first to have the test's end put back what was there.
	t.Setenv(noWorkDirVar, "1")
	if !l.skipWorkDir {
		if err := os.Unsetenv(noWorkDirVar); err != nil {
			t.Fatal(err)
		}
	}
}

// shimIn writes a stand-in for claude in the folder at the path elem make
// up, which it creates, and returns its path.
func shimIn(t *testing.T, elem ...string) string {
	t.Helper()
	dir := filepath.Join(elem...)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return writeShim(t, dir)
}

// pathOf returns entries as the value of PATH.
func pathOf(entries ...string) string {
	value := ""
	for i, entry := range entries {
		if i > 0 {
			value += string(os.PathListSeparator)
		}
		value += entry
	}
	return value
}

func TestLocate(t *testing.T) {
	work := t.TempDir()
	shimIn(t, work, "bin")
	onPath, elsewhere := shimIn(t, t.TempDir()), shimIn(t, t.TempDir())
	missing, folder := filepath.Join(t.TempDir(), "claude"), t.TempDir()
	tests := []struct {
		name       string
		configured string
		want       string
		wantErr    error
	}{
		{name: "an absolute path", configured: elsewhere, want: elsewhere},
		{name: "an absolute path with nothing there", configured: missing, want: missing},
		{name: "a folder", configured: folder, wantErr: ErrFolderClaudePath},
		{name: "nothing", configured: "", want: onPath},
		{name: "a name", configured: "claude", want: onPath},
		{name: "a file's whole name", configured: filepath.Base(onPath), want: onPath},
		{name: "a name PATH does not lead to", configured: "claude-next", wantErr: exec.ErrNotFound},
		{name: "a folder and a name", configured: "bin/claude", wantErr: ErrRelativeClaudePath},
		{name: "the working folder and a name", configured: "./claude", wantErr: ErrRelativeClaudePath},
		{name: "a path from the folder above", configured: "../" + filepath.Base(work) + "/bin/claude", wantErr: ErrRelativeClaudePath},
		{name: "a path from ~, which nothing expands", configured: "~/bin/claude", wantErr: ErrRelativeClaudePath},
	}
	for _, tt := range tests {
		for _, l := range lookups {
			t.Run(tt.name+" "+l.name, func(t *testing.T) {
				t.Chdir(work)
				t.Setenv("PATH", filepath.Dir(onPath))
				l.set(t)

				got, err := Locate(tt.configured)

				if got != tt.want || !errors.Is(err, tt.wantErr) {
					t.Errorf("Locate(%q) = %q, %v; want %q, %v", tt.configured, got, err, tt.want, tt.wantErr)
				}
			})
		}
	}
}

// An entry of PATH that is not absolute leads to another folder from each
// working folder, so what it finds is refused like any claude there, however
// os/exec is told to treat it.
func TestLocate_RefusesAClaudeInTheWorkingFolder(t *testing.T) {
	work, other := t.TempDir(), t.TempDir()
	shimIn(t, work)
	shimIn(t, work, "bin")
	shimIn(t, other)
	paths := map[string]string{
		"PATH names the working folder":              pathOf("."),
		"PATH names it ahead of another claude":      pathOf(".", other),
		"PATH names a folder in it ahead of another": pathOf("bin", other),
	}
	for name, path := range paths {
		for _, configured := range []string{"", "claude"} {
			for _, l := range lookups {
				t.Run(name+" "+l.name+", claudePath "+configured, func(t *testing.T) {
					t.Chdir(work)
					t.Setenv("PATH", path)
					l.set(t)

					got, err := Locate(configured)

					if got != "" || !errors.Is(err, ErrClaudeInWorkDir) {
						t.Errorf("Locate(%q) = %q, %v; want ErrClaudeInWorkDir", configured, got, err)
					}
				})
			}
		}
	}
}

func TestLocate_TakesAnAbsoluteEntryAheadOfARelativeOne(t *testing.T) {
	work := t.TempDir()
	shimIn(t, work, "bin")
	onPath := shimIn(t, t.TempDir())
	for _, l := range lookups {
		t.Run(l.name, func(t *testing.T) {
			t.Chdir(work)
			t.Setenv("PATH", pathOf(filepath.Dir(onPath), "bin"))
			l.set(t)

			if got, err := Locate(""); got != onPath || err != nil {
				t.Errorf("Locate = %q, %v; want %q", got, err, onPath)
			}
		})
	}
}

// The server's log and the doctor show these as they are.
func TestLocate_RefusalsSayWhatToCorrect(t *testing.T) {
	root := t.TempDir()
	work := filepath.Join(root, "work")
	inWorkDir, besideIt := shimIn(t, work, "bin"), shimIn(t, root, "bin")
	t.Chdir(work)

	_, err := Locate("bin/claude")
	want := `claudePath is not an absolute path: "bin/claude"; ` +
		"set it in the Loadline config to the absolute path of claude, or leave it empty to use the claude on PATH"
	if err == nil || err.Error() != want {
		t.Errorf("a relative claudePath: %v\nwant %s", err, want)
	}

	// The entry need not lead to a folder in the working folder.
	for entry, claude := range map[string]string{"bin": inWorkDir, "../bin": besideIt} {
		t.Setenv("PATH", entry)
		_, err = Locate("")
		want = "refused to run a claude found through the working folder: " + claude +
			"; set claudePath in the Loadline config to the absolute path of the claude to run"
		if err == nil || err.Error() != want {
			t.Errorf("with %s on PATH: %v\nwant %s", entry, err, want)
		}
	}
}
