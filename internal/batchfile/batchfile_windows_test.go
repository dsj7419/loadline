package batchfile_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/batchfile"
)

// Each name stands for the file that Windows runs for it, by the name that
// cmd.exe finds it under too, or for itself where there is none.
func TestFileRun(t *testing.T) {
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	dir := t.TempDir()
	for _, file := range []string{"claude.cmd", "both.exe", "both.cmd", "gone.exe.cmd", "gone.cmd.bat", "tool.js.cmd"} {
		if err := os.WriteFile(filepath.Join(dir, file), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	for _, tc := range []struct{ program, want string }{
		{program: dir + `\claude.cmd`, want: `claude.cmd`},
		{program: dir + `\claude`, want: `claude.cmd`},
		{program: dir + `\claude.cmd.`, want: `claude.cmd`},
		{program: dir + `\claude.cmd `, want: `claude.cmd`},
		{program: dir + `\claude.cmd\.`, want: `claude.cmd`},
		{program: dir + `\claude.cmd \.`, want: `claude.cmd`},
		{program: dir + `\claude.cmd\...`, want: `claude.cmd`},
		{program: dir + `\sub\..\claude.cmd`, want: `claude.cmd`},
		{program: filepath.ToSlash(dir) + `/claude.cmd`, want: `claude.cmd`},
		{program: dir + `\both`, want: `both.exe`},
		{program: dir + `\gone.exe`, want: `gone.exe`},
		{program: dir + `\gone.cmd`, want: `gone.cmd`},
		{program: dir + `\tool.js`, want: `tool.js.cmd`},
		{program: dir + `\missing`, want: `missing`},
		{program: `claude`, want: `claude.cmd`},
	} {
		if got, want := batchfile.FileRun(tc.program), filepath.Join(dir, tc.want); got != want {
			t.Errorf("FileRun(%q) = %q, want %q", tc.program, got, want)
		}
	}
	if got := batchfile.FileRun("missing"); got != "missing" {
		t.Errorf("FileRun(%q) = %q, want it as it is", "missing", got)
	}
}

// Windows gets the name as it is written, which behind \\?\ is another than
// the one that FileRun reads.
func TestWithExtension(t *testing.T) {
	t.Setenv("PATHEXT", ".COM;.EXE;.BAT;.CMD")
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude.exe"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ program, want string }{
		{program: dir + `\.\claude`, want: dir + `\.\claude.exe`},
		{program: dir + `\.\claude.exe`, want: dir + `\.\claude.exe`},
		{program: dir + `\claude.exe.`, want: dir + `\claude.exe.`},
		{program: `\\?\` + dir + `\claude`, want: `\\?\` + dir + `\claude.exe`},
		{program: dir + `\missing`, want: dir + `\missing`},
	} {
		if got := batchfile.WithExtension(tc.program); got != tc.want {
			t.Errorf("WithExtension(%q) = %q, want %q", tc.program, got, tc.want)
		}
	}
}
