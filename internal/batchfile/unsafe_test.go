package batchfile_test

import (
	"errors"
	"syscall"
	"testing"

	"github.com/dsj7419/loadline/internal/batchfile"
)

func TestLineError(t *testing.T) {
	err := error(&batchfile.LineError{Length: 9000})

	if want := "cmd.exe takes at most 8191 characters for a batch file, and this command line has 9000"; err.Error() != want || !errors.Is(err, syscall.E2BIG) {
		t.Errorf("the error is %q, want %q, which wraps %v", err, want, syscall.E2BIG)
	}
}

func TestCheck(t *testing.T) {
	const program = `C:\npm\claude.cmd`
	for _, char := range "\"%&|<>^\r\n\x00" {
		unsafe := "a" + string(char) + "b"
		inPath := `C:\` + unsafe + `\claude.cmd`
		for _, tc := range []struct {
			program string
			args    []string
			want    batchfile.UnsafeError
		}{
			{program: inPath, args: []string{unsafe}, want: batchfile.UnsafeError{Program: inPath, Arg: -1, Char: char}},
			{program: program, args: []string{unsafe, "b"}, want: batchfile.UnsafeError{Program: program, Arg: 0, Char: char}},
			{program: program, args: []string{"b", unsafe, unsafe}, want: batchfile.UnsafeError{Program: program, Arg: 1, Char: char}},
		} {
			err := batchfile.Check(tc.program, tc.args)

			if refused, ok := errors.AsType[*batchfile.UnsafeError](err); !ok || *refused != tc.want || !errors.Is(err, batchfile.ErrUnsafe) {
				t.Errorf("Check(%q, %q) = %#v, want %#v, which is ErrUnsafe", tc.program, tc.args, err, tc.want)
			}
		}
	}

	through := `\\?\C:\npm\claude.cmd`
	want := batchfile.UnsafeError{Program: through, Arg: -1, Char: '?'}
	if refused, ok := errors.AsType[*batchfile.UnsafeError](batchfile.Check(through, nil)); !ok || *refused != want {
		t.Errorf("Check(%q) = %#v, want %#v", through, refused, want)
	}

	safe := []string{"", "a b", "(a)", "a,b;c=d", "a@b", "a'b", "a\u00a0b", "why?", "fix it!", "a!OS!b", `C:\x\`, "/?"}
	for _, folder := range []string{"npm", "a b", "a(b)", "a,b;c=d", "a@b", "a'b", "a\u00a0b", "a!b", "a!OS!b"} {
		if err := batchfile.Check(`C:\`+folder+`\claude.cmd`, safe); err != nil {
			t.Errorf("Check with the folder %q and the arguments %q = %v, want no error", folder, safe, err)
		}
	}
}
