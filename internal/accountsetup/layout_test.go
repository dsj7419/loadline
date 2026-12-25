package accountsetup

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewLayout_Names(t *testing.T) {
	home := t.TempDir()
	for _, name := range []string{"b", "work", "a1", "z9z", strings.Repeat("a", 16)} {
		l, err := NewLayout(home, name, "", true)
		want := Layout{
			Home: home, Main: filepath.Join(home, ".claude"), Folder: filepath.Join(home, ".claude-"+name),
			Name: name, Windows: true,
		}
		if err != nil || l != want {
			t.Errorf("NewLayout of %q = %+v, %v; want %+v", name, l, err, want)
		}
	}
	for _, name := range []string{
		"", "B", "bB", "1b", "a-b", "a_b", "a.b", ".", "..", "a/b", `a\b`, "../b", "a b", " b", "b ", "b\n", "b\x00",
		"é", "~", "*", "a:b", strings.Repeat("a", 17),
	} {
		if l, err := NewLayout(home, name, "", false); !errors.Is(err, ErrBadName) || l != (Layout{}) {
			t.Errorf("NewLayout of %q = %+v, %v; want ErrBadName", name, l, err)
		}
	}
}

func TestNewLayout_RefusesAHomeThatIsNotAbsolute(t *testing.T) {
	for _, home := range []string{"", "home", filepath.Join(".", "home")} {
		if l, err := NewLayout(home, "b", "", false); err == nil || !strings.Contains(err.Error(), "not an absolute path") || l != (Layout{}) {
			t.Errorf("NewLayout in %q = %+v, %v; want that it is not absolute", home, l, err)
		}
	}
}

// claude can have been found by another path than the home directory's, where
// that is a link or goes through one.
func TestNewLayout_BinIsFoundByWhateverPath(t *testing.T) {
	top := t.TempDir()
	home, alias := filepath.Join(top, "home"), filepath.Join(top, "alias")
	bin := filepath.Join(".local", "bin")
	folderAt(t, filepath.Join(home, bin))
	folderAt(t, filepath.Join(home, "bin"))
	linkAt(t, alias, home)
	for _, tt := range []struct{ home, bin, want string }{
		{alias, filepath.Join(home, bin), filepath.Join(alias, bin)},
		{home, filepath.Join(alias, bin), filepath.Join(home, bin)},
		{alias, filepath.Join(home, "bin"), ""},
	} {
		if l, err := NewLayout(tt.home, "b", tt.bin, false); err != nil || l.Bin != tt.want {
			t.Errorf("in %s, claude found in %s: Bin = %q, %v; want %q", tt.home, tt.bin, l.Bin, err, tt.want)
		}
	}
}

func TestNewLayout_BinIsTheNativeInstallAlone(t *testing.T) {
	home := t.TempDir()
	native := filepath.Join(home, ".local", "bin")
	for bin, want := range map[string]string{
		"":                                    "",
		native:                                native,
		native + string(filepath.Separator):   native,
		filepath.Join(home, ".local"):         "",
		filepath.Join(home, "npm", "bin"):     "",
		filepath.Join(home, ".local", "bin2"): "",
	} {
		l, err := NewLayout(home, "b", bin, false)
		if err != nil || l.Bin != want {
			t.Errorf("claude found in %q: Bin = %q, %v; want %q", bin, l.Bin, err, want)
		}
	}
}
