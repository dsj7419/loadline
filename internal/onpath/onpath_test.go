package onpath_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/onpath"
)

const name = "loadline-helper"

func TestFind(t *testing.T) {
	// Some shells set it, and Windows then skips the working folder by itself.
	const skipWorkDir = "NoDefaultCurrentDirectoryInExePath"
	t.Setenv(skipWorkDir, "")
	if err := os.Unsetenv(skipWorkDir); err != nil {
		t.Fatal(err)
	}
	first, second, empty := t.TempDir(), t.TempDir(), t.TempDir()
	inFirst, inSecond := putProgram(t, first), putProgram(t, second)
	aboveFirst, firstName := filepath.Split(first)
	for _, tc := range []struct {
		name    string
		path    []string
		workDir string
		want    string
	}{
		{name: "in a folder on PATH", path: []string{empty, first}, workDir: empty, want: inFirst},
		{name: "in two", path: []string{second, first}, workDir: empty, want: inSecond},
		{name: "in none", path: []string{empty}, workDir: empty},
		{name: "no PATH", workDir: empty},
		{name: "only in the working folder", path: []string{empty}, workDir: first},
		{name: "another copy in the working folder", path: []string{second}, workDir: first, want: inSecond},
		{name: "in the working folder, which is on PATH", path: []string{first}, workDir: first, want: inFirst},
		{name: "by a relative entry", path: []string{"."}, workDir: first},
		{name: "by a relative entry to a folder below", path: []string{firstName}, workDir: aboveFirst},
		{name: "by a relative entry before another", path: []string{".", second}, workDir: first, want: inSecond},
		{name: "by an empty entry before another", path: []string{"", second}, workDir: first, want: inSecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(tc.workDir)
			t.Setenv("PATH", strings.Join(tc.path, string(os.PathListSeparator)))

			got, found := onpath.Find(name)

			if got != tc.want || found != (tc.want != "") {
				t.Errorf("Find = %q, %v; want %q", got, found, tc.want)
			}
		})
	}
}

// putProgram puts an empty program, which nothing here runs, into folder and
// returns its path.
func putProgram(t *testing.T, folder string) string {
	t.Helper()
	path := filepath.Join(folder, name)
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	filetest.Write(t, path, nil)
	if err := os.Chmod(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}
