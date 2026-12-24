package batchfile_test

import (
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/batchfile"
)

func TestIs(t *testing.T) {
	for path, want := range map[string]bool{
		`C:\npm\claude.cmd`:  true,
		`C:\npm\CLAUDE.BAT`:  true,
		`claude.Cmd`:         true,
		`C:\npm\claude.exe`:  false,
		`C:\npm.cmd\claude`:  false,
		`C:\npm\claude.cmdx`: false,
		`C:\npm\claude.cmd.`: false,
		``:                   false,
	} {
		if got := batchfile.Is(path); got != want {
			t.Errorf("Is(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestActsOn(t *testing.T) {
	const acted = "\"%!&|<>^\r\n\x00"
	for char := range rune(0x3100) {
		if got, want := batchfile.ActsOn(char), strings.ContainsRune(acted, char); got != want {
			t.Errorf("ActsOn(%U) = %v, want %v", char, got, want)
		}
	}
}

func TestFirst(t *testing.T) {
	for _, tc := range []struct {
		text  string
		char  rune
		found bool
	}{
		{text: "a^b&c", char: '^', found: true},
		{text: "é\n", char: '\n', found: true},
		{text: "\x00", char: 0, found: true},
		{text: "fix the bug"},
		{text: ""},
	} {
		if char, found := batchfile.First(tc.text, batchfile.ActsOn); char != tc.char || found != tc.found {
			t.Errorf("First(%q) = %q, %v; want %q, %v", tc.text, char, found, tc.char, tc.found)
		}
	}
}

func TestRefusal(t *testing.T) {
	const program = "C:\\a\x1bb\\claude.cmd"
	for _, tc := range []struct {
		arg  int
		char rune
		want string
	}{
		{arg: -1, char: '&', want: `C:\a\x1bb\claude.cmd is a batch file, and cmd.exe would act on the '&' in its path`},
		{arg: 0, char: '%', want: `C:\a\x1bb\claude.cmd is a batch file, and cmd.exe would act on the '%' in argument 1`},
		{arg: 1, char: ' ', want: `C:\a\x1bb\claude.cmd is a batch file, and cmd.exe would act on the blank in argument 2`},
		{arg: 1, char: '\r', want: `C:\a\x1bb\claude.cmd is a batch file, and cmd.exe would act on the character U+000D in argument 2`},
	} {
		if got := batchfile.Refusal(program, tc.arg, tc.char); got != tc.want {
			t.Errorf("Refusal(%d, %q) = %q, want %q", tc.arg, tc.char, got, tc.want)
		}
	}
}
