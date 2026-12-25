package shellinit_test

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/shellinit"
)

var shells = []shellinit.Shell{shellinit.Bash, shellinit.Zsh}

// installed is where loadline is in the golden files of this system.
func installed() (system, exe string) {
	if runtime.GOOS == "windows" {
		return "windows", `C:\Users\Example User\AppData\Local\loadline\bin\loadline.exe`
	}
	return "unix", "/opt/loadline/bin/loadline"
}

func TestScript_Golden(t *testing.T) {
	system, exe := installed()
	for _, shell := range shells {
		t.Run(string(shell), func(t *testing.T) {
			want, err := os.ReadFile(filepath.Join("testdata", string(shell)+"-"+system+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			got, err := shellinit.Script(shell, exe)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Errorf("the script is\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestScript_QuotesTheExecutable(t *testing.T) {
	dir := "/opt/"
	if runtime.GOOS == "windows" {
		dir = "C:/tools/"
	}
	for name, quoted := range map[string]string{
		"it's":          `it'\''s'`,
		"$(x)":          `$(x)'`,
		"`x`":           "`x`'",
		`"x"`:           `"x"'`,
		"%PATH%":        `%PATH%'`,
		"\u2018a\u2019": "\u2018a\u2019'",
		"\u00e9":        "\u00e9'",
		"\U0001F600":    "\U0001F600'",
	} {
		t.Run(name, func(t *testing.T) {
			for _, shell := range shells {
				got, err := shellinit.Script(shell, filepath.FromSlash(dir+name))
				if err != nil {
					t.Fatal(err)
				}
				if want := "'" + dir + quoted; !strings.Contains(got, want) {
					t.Errorf("the %s script is\n%s\nwant %s in it", shell, got, want)
				}
			}
		})
	}
}

func TestScript_RefusesALineBreakOrNUL(t *testing.T) {
	_, exe := installed()
	for _, shell := range shells {
		for _, bad := range []string{"\x00", "\n", "\r"} {
			got, err := shellinit.Script(shell, exe+bad+"x")
			if got != "" || !errors.Is(err, shellinit.ErrUnquotable) {
				t.Errorf("the %s script for a path with %q is %q, %v; want ErrUnquotable", shell, bad, got, err)
			}
		}
	}
}

func TestScript_RefusesARelativePath(t *testing.T) {
	for _, shell := range shells {
		if got, err := shellinit.Script(shell, "loadline"); got != "" || err == nil || !strings.Contains(err.Error(), "not absolute") {
			t.Errorf("the %s script for a relative path is %q, %v; want that it is not absolute", shell, got, err)
		}
	}
}

func TestScript_RefusesAnotherShell(t *testing.T) {
	_, exe := installed()
	if got, err := shellinit.Script("fish", exe); got != "" || err == nil || !strings.Contains(err.Error(), `"fish"`) {
		t.Errorf("the script for fish is %q, %v; want an error that names it", got, err)
	}
}

func TestParse(t *testing.T) {
	for name, want := range map[string]shellinit.Shell{"bash": shellinit.Bash, "zsh": shellinit.Zsh} {
		if got, err := shellinit.Parse(name); got != want || err != nil {
			t.Errorf("Parse(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	for name, reasons := range map[string][]string{
		"fish":       {`"fish"`, "only for bash or zsh"},
		"":           {`""`, "only for bash or zsh"},
		"Bash":       {`"Bash"`, "only for bash or zsh"},
		"pwsh":       {"PowerShell is not supported yet", "loadline start"},
		"powershell": {"PowerShell is not supported yet", "loadline start"},
	} {
		got, err := shellinit.Parse(name)
		if got != "" || err == nil {
			t.Errorf("Parse(%q) = %q, %v; want an error", name, got, err)
			continue
		}
		for _, reason := range reasons {
			if !strings.Contains(err.Error(), reason) {
				t.Errorf("Parse(%q) says %q, want %q in it", name, err, reason)
			}
		}
	}
}
