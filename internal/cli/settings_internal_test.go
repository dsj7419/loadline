package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Two spellings share a settings file exactly when their keys are equal, and
// the file is named as the first of them was written, in its own letter case.
func TestSettingsFiles_TakesEachConfigDirOnceHoweverSpelled(t *testing.T) {
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	const (
		longerInLower, itsLower = "\u023Acme", "\u2C65cme"
		longS, plainS           = "\u017Fite", "site"
	)
	for _, dir := range []string{"Acme", "harbor-api", longerInLower, itsLower, longS, plainS} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	sep := string(filepath.Separator)
	acme, harbor := cwd+sep+"Acme", cwd+sep+"harbor-api"
	root := filepath.VolumeName(cwd) + sep
	settingsIn := func(dir string) string { return filepath.Join(dir, "settings.json") }

	type row struct {
		name       string
		dirs, want []string
	}
	rows := []row{
		{
			name: "trailing separator, dot segments and relative",
			dirs: []string{acme, acme + sep, acme + sep + ".", harbor + sep + ".." + sep + "Acme", "Acme", "." + sep + "Acme" + sep + sep},
			want: []string{settingsIn(acme)},
		},
		{
			name: "different directories in the order given",
			dirs: []string{harbor, acme, harbor},
			want: []string{settingsIn(harbor), settingsIn(acme)},
		},
		{
			name: "empty is the current directory",
			dirs: []string{"", ".", cwd},
			want: []string{settingsIn(cwd)},
		},
		{
			name: "root",
			dirs: []string{root, root + ".", root + ".."},
			want: []string{root + "settings.json"},
		},
		{
			name: "letters equal only when compared without case",
			dirs: []string{longS, plainS},
			want: []string{settingsIn(cwd + sep + longS), settingsIn(cwd + sep + plainS)},
		},
	}
	if runtime.GOOS == "windows" {
		rows = append(rows,
			row{
				name: "letter case and forward slashes",
				dirs: []string{acme, strings.ToUpper(acme), strings.ToLower(acme), filepath.ToSlash(acme) + "/"},
				want: []string{settingsIn(acme)},
			},
			row{
				name: "blank and separator at the end",
				dirs: []string{acme + ` \`},
				want: []string{settingsIn(acme)},
			},
			row{
				name: "dots and blanks at the end",
				dirs: []string{acme, acme + " ", acme + ".", acme + `. \`, acme + ` \. \`},
				want: []string{settingsIn(acme)},
			},
			row{
				name: "first spelling names the file",
				dirs: []string{strings.ToUpper(acme), acme},
				want: []string{settingsIn(strings.ToUpper(acme))},
			},
			row{
				name: "letter whose lower case has another length",
				dirs: []string{longerInLower, itsLower},
				want: []string{settingsIn(cwd + sep + longerInLower)},
			},
			row{
				name: "extended-length path resolves to the same file",
				dirs: []string{acme, `\\?\` + acme},
				want: []string{settingsIn(acme)},
			},
		)
	} else {
		rows = append(rows, row{
			name: "letter whose lower case has another length",
			dirs: []string{longerInLower, itsLower},
			want: []string{settingsIn(cwd + sep + longerInLower), settingsIn(cwd + sep + itsLower)},
		})
	}
	for _, tc := range rows {
		t.Run(tc.name, func(t *testing.T) {
			got, err := settingsFiles(tc.dirs)
			if err != nil {
				t.Fatalf("settingsFiles(%q): %v", tc.dirs, err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("settingsFiles(%q) = %q, want %q", tc.dirs, got, tc.want)
			}
		})
	}
}

// Command Prompt puts no home folder in for ~, and bash puts none in
// --config-dir=~/, so the path can arrive as it was typed.
func TestSettingsFiles_ReadsALeadingTildeAsTheHomeFolder(t *testing.T) {
	home := t.TempDir()
	setUserHome(t, home)
	t.Chdir(t.TempDir())
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	sep := string(filepath.Separator)
	work := home + sep + ".claude-work"
	below := func(names ...string) string { return cwd + sep + strings.Join(names, sep) }
	for _, dir := range []string{
		work, below("~", ".claude-work"), below("~acme", ".claude-work"), below("harbor-api", "~", ".claude-work"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name string
		dirs []string
		want string
	}{
		{name: "slash", dirs: []string{"~/.claude-work"}, want: work},
		{name: "backslash", dirs: []string{`~\.claude-work`}, want: work},
		{name: "the home folder itself", dirs: []string{"~/"}, want: home},
		{name: "one folder with a tilde and in full", dirs: []string{"~/.claude-work", work, `~\.claude-work`}, want: work},
		{name: "a folder named ~", dirs: []string{"./~/.claude-work"}, want: below("~", ".claude-work")},
		{name: "a tilde alone", dirs: []string{"~"}, want: below("~")},
		{name: "a tilde before a name", dirs: []string{"~acme/.claude-work"}, want: below("~acme", ".claude-work")},
		{name: "a tilde within a path", dirs: []string{"harbor-api/~/.claude-work"}, want: below("harbor-api", "~", ".claude-work")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := settingsFiles(tc.dirs)
			if err != nil {
				t.Fatalf("settingsFiles(%q): %v", tc.dirs, err)
			}
			if want := []string{filepath.Join(tc.want, "settings.json")}; !slices.Equal(got, want) {
				t.Errorf("settingsFiles(%q) = %q, want %q", tc.dirs, got, want)
			}
		})
	}
}

func TestSettingsFiles_NeedsAKnownHomeOnlyForALeadingTilde(t *testing.T) {
	setUserHome(t, "")
	dir := t.TempDir()

	got, err := settingsFiles([]string{dir})
	if want := []string{filepath.Join(dir, "settings.json")}; err != nil || !slices.Equal(got, want) {
		t.Errorf("settingsFiles(%q) = %q, %v; want %q", dir, got, err, want)
	}

	_, err = settingsFiles([]string{dir, "~/.claude-work"})
	if want := `--config-dir "~/.claude-work" starts from the home directory, which is not known`; err == nil || err.Error() != want {
		t.Errorf("settingsFiles with ~/ and no home = %v, want %s", err, want)
	}
}

func setUserHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}
