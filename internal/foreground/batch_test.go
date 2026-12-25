package foreground

import (
	"errors"
	"fmt"
	"testing"
)

// cmd.exe acts on these characters inside quotes too, or ends the quotes or
// the line at them.
const unsafeInABatchFile = "\"%&|<>^\r\n\x00"

func TestCheckBatch(t *testing.T) {
	const safe = "fix the bug"
	for _, char := range unsafeInABatchFile {
		unsafe := "a" + string(char) + "b"
		for _, program := range []string{`C:\npm\claude.cmd`, `X.BAT`, `C:\Jane Doe\npm\Claude.Cmd`} {
			t.Run(fmt.Sprintf("%q in the second argument of %s", char, program), func(t *testing.T) {
				assertRefusal(t, checkBatch("windows", program, []string{safe, unsafe, unsafe}), BatchError{Program: program, Arg: 1, Char: char})
			})
			t.Run(fmt.Sprintf("%q in the first argument of %s", char, program), func(t *testing.T) {
				assertRefusal(t, checkBatch("windows", program, []string{unsafe, safe}), BatchError{Program: program, Arg: 0, Char: char})
			})
		}
		t.Run(fmt.Sprintf("%q in the path", char), func(t *testing.T) {
			program := `C:\` + unsafe + `\claude.cmd`
			assertRefusal(t, checkBatch("windows", program, []string{unsafe}), BatchError{Program: program, Arg: -1, Char: char})
		})
		t.Run(fmt.Sprintf("%q where no cmd.exe reads it", char), func(t *testing.T) {
			for _, tc := range []struct{ goos, program string }{
				{goos: "windows", program: `C:\` + unsafe + `\claude.exe`},
				{goos: "windows", program: `C:\claude.cmd\claude`},
				{goos: "linux", program: "/srv/" + unsafe + "/claude.cmd"},
				{goos: "darwin", program: "/srv/" + unsafe + "/claude.bat"},
			} {
				if err := checkBatch(tc.goos, tc.program, []string{unsafe}); err != nil {
					t.Errorf("checkBatch(%q, %q, %q) = %v, want no error", tc.goos, tc.program, unsafe, err)
				}
			}
		})
	}

	// cmd.exe opens no path that begins with \\?\, the only kind to hold a
	// question mark.
	t.Run("a question mark in the path", func(t *testing.T) {
		program := `\\?\C:\npm\claude.cmd`
		assertRefusal(t, checkBatch("windows", program, nil), BatchError{Program: program, Arg: -1, Char: '?'})
	})

	// What cmd.exe reads as it is once each part of the line is in quotes.
	t.Run("what a batch file takes", func(t *testing.T) {
		args := []string{"a b", "(urgent)", "é", `C:\x\`, "", "why?", "a,b;c=d", "a@b", "a\u00a0b", "a\tb", "--resume", "fix it!", "a!OS!b"}
		for _, program := range []string{
			`C:\npm\claude.cmd`, `C:\Program Files (x86)\claude.cmd`, `C:\Tools(x64)\claude.cmd`, `C:\a,b;c=d\claude.bat`,
			`C:\a b@c\claude.cmd`, "C:\\a\u00a0b\\claude.cmd", `\\.\C:\npm\claude.cmd`,
			`C:\a!OS!b\claude.cmd`,
		} {
			if err := checkBatch("windows", program, args); err != nil {
				t.Errorf("checkBatch(%q, %q) = %v, want no error", program, args, err)
			}
		}
	})
}

func assertRefusal(t *testing.T, err error, want BatchError) {
	t.Helper()
	refused, ok := errors.AsType[*BatchError](err)
	if !ok || *refused != want {
		t.Fatalf("the refusal is %#v, want %#v", err, want)
	}
	if !errors.Is(err, ErrUnsafeBatch) {
		t.Errorf("errors.Is(%v, ErrUnsafeBatch) = false, want true", err)
	}
}

// The refusal is printed on a terminal. It counts arguments from 1, as a
// person does, and does not repeat one, which can be a whole prompt.
func TestBatchError_SaysWhereTheCharacterIs(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  BatchError
		want string
	}{
		{
			name: "in the path", err: BatchError{Program: `C:\a&b\claude.cmd`, Arg: -1, Char: '&'},
			want: `C:\a&b\claude.cmd is a batch file, and cmd.exe would act on the '&' in its path`,
		},
		{
			name: "in the first argument", err: BatchError{Program: `C:\npm\claude.cmd`, Arg: 0, Char: '%'},
			want: `C:\npm\claude.cmd is a batch file, and cmd.exe would act on the '%' in argument 1`,
		},
		{
			name: "a line feed in the path", err: BatchError{Program: "C:\\a\nb\\claude.cmd", Arg: -1, Char: '\n'},
			want: `C:\a\nb\claude.cmd is a batch file, and cmd.exe would act on the character U+000A in its path`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
		})
	}
}

// The refusal is printed on a terminal, and names what helps for a share and
// for a folder on a drive.
func TestWorkDirError_SaysWhatHelps(t *testing.T) {
	for _, tc := range []struct{ name, dir, shown string }{
		{name: "a share", dir: `\\srv\acme\harbor-api`, shown: `\\srv\acme\harbor-api`},
		{name: `a folder through \\?\`, dir: `\\?\C:\work`, shown: `\\?\C:\work`},
		{name: "a name that would act on the terminal", dir: "\\\\srv\\acme\\a\u202eb", shown: `\\srv\acme\a\u202eb`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := "cmd.exe, which runs batch files, cannot work in " + tc.shown +
				"; go to that folder by a drive letter (a network share can be mapped to one), or use a claude that is a program and not a batch file"
			if got := (&WorkDirError{Dir: tc.dir}).Error(); got != want {
				t.Errorf("Error() = %q, want %q", got, want)
			}
		})
	}
}
