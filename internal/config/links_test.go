package config_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/projectmap"
)

// makeFolder makes the folder that names lead to below top, and returns its
// path.
func makeFolder(t *testing.T, top string, names ...string) string {
	t.Helper()
	path := filepath.Join(append([]string{top}, names...)...)
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// brokenLink makes link lead to a folder that is then taken away.
func brokenLink(t *testing.T, link string) {
	t.Helper()
	target := makeFolder(t, t.TempDir(), "dotfiles")
	linkTo(t, link, target)
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
}

// The user has a config there. Without its account map, Claude Code would run
// in the wrong account, and nothing would say so.
func TestLoad_ABrokenLinkIsNotAMissingFile(t *testing.T) {
	for name, tt := range map[string]struct{ link, path string }{
		"the file":            {link: "config.json", path: "config.json"},
		"its folder":          {link: "loadline", path: "loadline/config.json"},
		"a folder above that": {link: "dotfiles", path: "dotfiles/config/loadline/config.json"},
	} {
		t.Run(name, func(t *testing.T) {
			top := t.TempDir()
			link, path := filepath.Join(top, tt.link), filepath.Join(top, tt.path)
			brokenLink(t, link)
			want := "read config " + path + ": " + link + " is a link, and its target is not there"

			cfg, err := config.Load(path, home)
			if err == nil || err.Error() != want || !reflect.DeepEqual(cfg, config.Config{}) {
				t.Errorf("Load = %+v, error\n%v\nwant no config and\n%s", cfg, err, want)
			}
			if errors.Is(err, fs.ErrNotExist) {
				t.Errorf("Load: %v reads as a missing file", err)
			}

			cfg, warning, mapErr := config.LoadAccountMap(path, home)
			if mapErr == nil || mapErr.Error() != want || warning != nil || !reflect.DeepEqual(cfg, config.Config{}) {
				t.Errorf("LoadAccountMap = %+v, warning %v, error\n%v\nwant no config, no warning and\n%s", cfg, warning, mapErr, want)
			}
		})
	}
}

func TestLoad_NoConfigGivesTheDefaults(t *testing.T) {
	top := t.TempDir()
	linked := filepath.Join(top, "linked")
	linkTo(t, linked, makeFolder(t, top, "folder"))
	for name, folder := range map[string]string{
		"in a folder that is there":           filepath.Join(top, "folder"),
		"in a folder that was never made":     filepath.Join(top, "absent"),
		"below a folder that was never made":  filepath.Join(top, "absent", "loadline"),
		"in a folder that a link leads to":    linked,
		"below a folder that a link leads to": filepath.Join(linked, "loadline"),
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(folder, "config.json")

			cfg, err := config.Load(path, home)
			if err != nil || !reflect.DeepEqual(cfg, config.Defaults()) {
				t.Errorf("Load = %+v, %v; want the defaults", cfg, err)
			}
			cfg, warning, err := config.LoadAccountMap(path, home)
			if err != nil || warning != nil || !reflect.DeepEqual(cfg, config.Defaults()) {
				t.Errorf("LoadAccountMap = %+v, warning %v, error %v; want the defaults alone", cfg, warning, err)
			}
		})
	}
}

func TestLoad_ReadsAConfigThroughALink(t *testing.T) {
	top := t.TempDir()
	folder, linked := makeFolder(t, top, "dotfiles"), filepath.Join(top, "loadline")
	if err := os.WriteFile(filepath.Join(folder, "config.json"), []byte(`{"port":9000}`), 0o600); err != nil {
		t.Fatal(err)
	}
	linkTo(t, linked, folder)

	cfg, err := config.Load(filepath.Join(linked, "config.json"), home)
	if err != nil || cfg.Port != 9000 {
		t.Errorf("Load gave port %d, %v; want 9000", cfg.Port, err)
	}
}

// linkedHome returns a home directory that is a link, and its path without
// links.
func linkedHome(t *testing.T) (linked, physical string) {
	t.Helper()
	top, err := fsperm.FinalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	linked, physical = filepath.Join(top, "home"), makeFolder(t, top, "var", "home")
	linkTo(t, linked, physical)
	return linked, physical
}

// projectsOf returns a config with the accounts Main and Work and projects.
func projectsOf(projects ...config.ProjectSetting) config.Config {
	cfg := config.Defaults()
	cfg.Accounts = []config.AccountSetting{{ConfigDir: "~/.claude", Label: "Main"}, {ConfigDir: "~/.claude-work", Label: "Work"}}
	cfg.Projects = projects
	return cfg
}

func mustMap(t *testing.T, cfg config.Config, home string) *projectmap.Map {
	t.Helper()
	projects, err := cfg.ProjectMap(home)
	if err != nil {
		t.Fatalf("ProjectMap(%q): %v", home, err)
	}
	return projects
}

// assertAssignedBy fails the test unless dir belongs to the project whose path
// the user wrote as want, or to none if want is empty.
func assertAssignedBy(t *testing.T, projects *projectmap.Map, dir, want string) {
	t.Helper()
	if got, found := projects.Resolve(dir); got.Path != want || found != (want != "") {
		t.Errorf("Resolve(%q) = %+v, %t; want the project %q", dir, got, found, want)
	}
}

// Claude Code, and a shell opened there, know a folder in such a home directory
// by its real path.
func TestConfig_ProjectMapOfAHomeThatIsALink(t *testing.T) {
	linked, physical := linkedHome(t)
	top := filepath.Dir(linked)
	whole := config.ProjectSetting{Path: "~/**", Account: "Main"}
	for name, path := range map[string]string{
		"from the home directory":                    "~/work/**",
		"with the path of the link":                  filepath.Join(linked, "work"),
		"with the real path":                         filepath.Join(physical, "work"),
		"with a pattern that matches both paths":     filepath.Join(top, "**", "work"),
		"with a wildcard in place of the link":       filepath.Join(top, "*", "work"),
		"with a wildcard in the real path":           filepath.Join(top, "var", "*", "work"),
		"with forward slashes, and two of them once": filepath.ToSlash(top) + "//home/work/",
	} {
		t.Run(name, func(t *testing.T) {
			cfg := projectsOf(whole, config.ProjectSetting{Path: path, Account: "Work"})

			projects := mustMap(t, cfg, linked)

			for _, dir := range []string{linked, physical} {
				assertAssignedBy(t, projects, filepath.Join(dir, "work", "harbor-api"), path)
				assertAssignedBy(t, projects, filepath.Join(dir, "notes"), whole.Path)
			}
			if got := projects.Patterns(cfg.Accounts[1].Dir(linked)); !slices.Equal(got, []string{path}) {
				t.Errorf("the patterns of the account are %q, want %q as the user wrote it", got, path)
			}
		})
	}
}

// If the system cannot say where the home directory leads to, a pattern works
// as without a link.
func TestConfig_ProjectMapWithoutTheRealHome(t *testing.T) {
	// The path that comes with the error must not count.
	config.SetFinalPath(t, func(string) (string, error) { return rooted("/srv"), errors.New("the network path was not found") })

	projects := mustMap(t, projectsOf(config.ProjectSetting{Path: "~/work", Account: "Work"}), home)

	assertAssignedBy(t, projects, filepath.Join(home, "work", "harbor-api"), "~/work")
	assertAssignedBy(t, projects, filepath.FromSlash(rooted("/srv/work")), "")
}

// Every hook loads the config, and the home directory can be on a slow drive.
func TestConfig_OnlyTheMapLooksTheHomeUp(t *testing.T) {
	var asked []string
	config.SetFinalPath(t, func(path string) (string, error) {
		asked = append(asked, path)
		return path, nil
	})
	path := writeConfig(t, withProjects(project(t, "~/work", "Work"), project(t, "~/notes", "Main")))

	cfg, err := config.Load(path, home)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := config.LoadAccountMap(path, home); err != nil {
		t.Fatal(err)
	}
	mustMap(t, projectsOf(), home)
	if len(asked) != 0 {
		t.Errorf("looked up %q to read a config, or for a map without projects", asked)
	}

	mustMap(t, cfg, home)
	if !slices.Equal(asked, []string{home}) {
		t.Errorf("looked up %q for the map, want %q once", asked, home)
	}
}
