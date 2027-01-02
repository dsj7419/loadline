package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// missingDrive returns a drive that isn't there, such as Q:.
func missingDrive(t *testing.T) string {
	t.Helper()
	drives, err := windows.GetLogicalDrives()
	if err != nil {
		t.Fatal(err)
	}
	for i := range 26 {
		if drives&(1<<i) == 0 {
			return string(rune('A'+i)) + ":"
		}
	}
	skiptest.OutsideCI(t, "every drive letter is taken")
	return ""
}

func TestDefaultPaths_LoadlineHomeIsTakenWithoutItsPrefix(t *testing.T) {
	top := t.TempDir()
	home := makeFolder(t, top, "home")
	missing := filepath.Join(top, "new", "loadline")
	noDrive := missingDrive(t) + `\loadline`
	for _, tt := range []struct{ name, value, want string }{
		{`\\?\`, `\\?\` + home, home},
		{`\\.\`, `\\.\` + home, home},
		{`\??\`, `\??\` + home, home},
		{"forward slashes", "//?/" + filepath.ToSlash(home) + "/", home},
		{"forward slashes after the prefix", `\\?\` + filepath.ToSlash(home), home},
		{"a way back up", `\\?\` + home + `\a\..`, home},
		{"a dot that Windows drops", `\\.\` + home + ".", home},
		{"a dot that Windows drops, above a folder that isn't there", `\\.\` + home + `.\new`, filepath.Join(home, "new")},
		{"a folder that isn't there", `\\?\` + missing, missing},
		{"a folder that isn't there, as a device", `\\.\` + missing, missing},
		{"a drive that isn't there", `\\?\` + noDrive, noDrive},
		{"a share", `\\?\UNC\localhost\work\loadline`, `\\localhost\work\loadline`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("LOADLINE_HOME", tt.value)

			paths, err := config.DefaultPaths()

			if err != nil || paths.DataDir != tt.want || filepath.Dir(paths.ConfigFile) != tt.want {
				t.Errorf("DefaultPaths with %q = %+v, %v; want everything in %q", tt.value, paths, err, tt.want)
			}
		})
	}
}

// After \\?\ Windows takes a name as it is written, and without it, it drops a
// dot or a blank at the end.
func TestDefaultPaths_LoadlineHomeThatNeedsItsPrefixIsRefused(t *testing.T) {
	top := t.TempDir()
	makeFolder(t, top, "both")
	for _, name := range []string{"both.", "alone "} {
		literal := `\\?\` + filepath.Join(top, name)
		if err := os.Mkdir(literal, 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := os.Remove(literal); err != nil {
				t.Error(err)
			}
		})
	}
	in := func(name string) string { return filepath.Join(top, name) }
	for name, tt := range map[string]struct {
		value string
		taken string // for which Windows would take it, or none
	}{
		"both are there":                {`\\?\` + in("both."), in("both")},
		"the one without isn't there":   {`\\?\` + in("alone "), in("alone")},
		"neither is there":              {`\\?\` + in("new "), in("new")},
		"neither is there, a dot above": {`\\?\` + in(`new.\loadline`), in(`new\loadline`)},
		"a name that Windows keeps":     {`\\?\` + in("NUL"), `\\.\NUL`},
		"a dot after a share's name":    {`\\?\UNC\localhost\work.`, `\\localhost\work`},
		"a prefix behind the prefix":    {`\\?\UNC\?\C:\work`, `\\?\C:\work`},
		"a device behind the prefix":    {`\\?\UNC\.\C:\work`, `\\.\C:\work`},
		"a volume without a letter":     {value: `\\?\Volume{1a2b}\work`},
		"a device":                      {value: `\\.\pipe\work`},
		"a drive without a folder":      {value: `\\?\D:`},
	} {
		t.Run(name, func(t *testing.T) {
			want := `LOADLINE_HOME must lead to the same folder without the \\?\ before it, got "` + tt.value +
				`": Windows would take it for "` + tt.taken + `"`
			if tt.taken == "" {
				want = `LOADLINE_HOME must begin with a drive or a share, as D:\work and \\files\shared do, got "` + tt.value + `"`
			}
			t.Setenv("LOADLINE_HOME", tt.value)

			paths, err := config.DefaultPaths()

			if paths != (config.Paths{}) || err == nil || err.Error() != want {
				t.Errorf("DefaultPaths = %+v, %v; want the error\n%s", paths, err, want)
			}
		})
	}
}
