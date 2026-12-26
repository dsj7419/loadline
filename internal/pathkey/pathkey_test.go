package pathkey

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestKey(t *testing.T) {
	// want is written with forward slashes and compared with the system's own
	// separator, which is what a key is written with.
	for _, tc := range []struct {
		name, path string
		fold       bool
		want       string
	}{
		{name: "dot segments and trailing separator", path: "/srv/acme/a/../b/", want: "/srv/acme/b"},
		{name: "dot segments above the root", path: "/../srv/./acme", want: "/srv/acme"},
		{name: "doubled separators", path: "/srv//acme///code", want: "/srv/acme/code"},
		{name: "letter case kept", path: "/srv/Acme/\u0130\u023A", want: "/srv/Acme/\u0130\u023A"},
		{name: "letter case folded", path: "/srv/Acme/x/../CODE/", fold: true, want: "/srv/acme/code"},
		{name: "folded to a longer letter", path: "/srv/\u023ACME", fold: true, want: "/srv/\u2C65cme"},
		{name: "folded to a shorter letter", path: "/srv/\u0130ZM\u0130R", fold: true, want: "/srv/izmir"},
		{name: "letter that is lower case already", path: "/srv/\u017Fite", fold: true, want: "/srv/\u017Fite"},
		{name: "root", path: "/", fold: true, want: "/"},
		{name: "relative", path: "./Accounts//x/../B/", want: "Accounts/B"},
		{name: "relative, folded", path: "../Accounts/B", fold: true, want: "../accounts/b"},
		{name: "empty", path: "", want: "."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, want := key(tc.path, tc.fold), filepath.FromSlash(tc.want); got != want {
				t.Errorf("key(%q, %t) = %q, want %q", tc.path, tc.fold, got, want)
			}
		})
	}
}

func TestKey_FoldsLetterCaseOnlyOnWindows(t *testing.T) {
	want := "/srv/Acme"
	if runtime.GOOS == "windows" {
		want = `\srv\acme`
	}

	if got := Key("/srv/Acme/"); got != want {
		t.Errorf("Key = %q, want %q", got, want)
	}
}

func TestKey_WindowsVolumes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("drives and shares are part of Windows paths only")
	}
	for path, want := range map[string]string{
		`C:\Users\X\.claude-b\`: `c:\users\x\.claude-b`,
		`c:/users/x/.claude-b`:  `c:\users\x\.claude-b`,
		`D:\`:                   `d:\`,
		`D:/..`:                 `d:\`,
		`\\Files\Shared\Acme\`:  `\\files\shared\acme`,
		`//Files/Shared/Acme`:   `\\files\shared\acme`,
		`\\Files\Shared`:        `\\files\shared`,
		`\\?\D:\Work\Acme`:      `\\?\d:\work\acme`,
	} {
		if got := Key(path); got != want {
			t.Errorf("Key(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestIsSeparator(t *testing.T) {
	// Windows takes '/' too, though there it is not filepath.Separator.
	if !IsSeparator('/') {
		t.Error("IsSeparator('/') = false, want true")
	}
	if !IsSeparator(filepath.Separator) {
		t.Errorf("IsSeparator(%q) = false, want true", filepath.Separator)
	}
	if IsSeparator('a') {
		t.Error("IsSeparator('a') = true, want false")
	}
}
