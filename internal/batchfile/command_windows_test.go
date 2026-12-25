package batchfile_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/batchfile"
)

// batchFile makes an empty batch file in a folder of its own.
func batchFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "claude.cmd")
	if err := os.WriteFile(path, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// A batch file that takes its arguments by number sees the quotes around one,
// so an argument has them only when cmd.exe or the program could misread it.
func TestCommand_WritesTheLine(t *testing.T) {
	program := batchFile(t)
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "no arguments", want: ``},
		{name: "what needs no quotes", args: []string{"agents", "--json", "AZaz_09", "./a.b", `C:\x\y`, "/x"}, want: ` agents --json AZaz_09 ./a.b C:\x\y /x`},
		{name: "nothing", args: []string{"", "a"}, want: ` "" a`},
		{name: "a blank", args: []string{"fix it"}, want: ` "fix it"`},
		{name: "a variable between exclamation marks", args: []string{"a!OS!b"}, want: ` "a!OS!b"`},
		{name: "where cmd.exe splits", args: []string{"a,b", "a;b", "a=b", "a\tb"}, want: ` "a,b" "a;b" "a=b" "a` + "\t" + `b"`},
		{name: "brackets, a question mark and an at sign", args: []string{"(a)", "/?", "@a"}, want: ` "(a)" "/?" "@a"`},
		{name: "beyond ASCII", args: []string{"é", "a\u00a0b", "\u0661"}, want: ` "é" "a` + "\u00a0" + `b" "` + "\u0661" + `"`},
		{name: "backslashes before the closing quote", args: []string{`C:\a b\\`, `a\b c`}, want: ` "C:\a b\\\\" "a\b c"`},
		// A batch file that writes "%~1" puts a quote of its own after it.
		{name: "a backslash at the end", args: []string{`C:\x\`, `\`}, want: ` "C:\x\\" "\\"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := batchfile.Command(context.Background(), program, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			// Without /v:off, cmd.exe expands !OS! where the registry's
			// DelayedExpansion value says so, in quotes too.
			if want := `cmd.exe /d /v:off /s /c ""` + program + `"` + tc.want + `"`; cmd.SysProcAttr.CmdLine != want {
				t.Errorf("the line is\n%s\nwant\n%s", cmd.SysProcAttr.CmdLine, want)
			}
		})
	}
}

// Characters that nobody thinks of split an argument too, such as a vertical
// tab, so all but the known ones have quotes around them.
func TestCommand_LeavesOnlyWhatIsPlainWithoutQuotes(t *testing.T) {
	const plain = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.:/\\"
	program := batchFile(t)
	for char := range rune(0x100) {
		arg := "a" + string(char) + "b"
		if batchfile.Check(program, []string{arg}) != nil {
			continue
		}
		cmd, err := batchfile.Command(context.Background(), program, []string{arg})
		if err != nil {
			t.Fatal(err)
		}
		want := ` "` + arg + `""`
		if strings.ContainsRune(plain, char) {
			want = " " + arg + `"`
		}
		if !strings.HasSuffix(cmd.SysProcAttr.CmdLine, want) {
			t.Errorf("with %U in the argument the line is %q, want it to end in %q", char, cmd.SysProcAttr.CmdLine, want)
		}
	}
}

func TestCommand_StartsTheSystemsOwnCmd(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("COMSPEC", filepath.Join(t.TempDir(), "cmd.exe"))
	t.Setenv("PATH", t.TempDir())

	cmd, err := batchfile.Command(context.Background(), batchFile(t), nil)

	if err != nil || cmd.Path != filepath.Join(system, "cmd.exe") || cmd.Err != nil {
		t.Errorf("Command = %v, %v; want one that starts the cmd.exe in %s", cmd, err, system)
	}
}

func TestCommand_RefusesWhatItCannotRun(t *testing.T) {
	program, folder := batchFile(t), filepath.Join(t.TempDir(), "claude.cmd")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	around := len(`cmd.exe /d /v:off /s /c ""` + program + `" "`)
	for _, tc := range []struct {
		name    string
		program string
		args    []string
		want    error
	}{
		{name: "a character in the path, before the file is looked for", program: `C:\loadline-gone&\claude.cmd`, want: batchfile.ErrUnsafe},
		{name: "a character in an argument", program: program, args: []string{"a&b"}, want: batchfile.ErrUnsafe},
		{name: "a missing file", program: filepath.Join(filepath.Dir(folder), "loadline-gone.cmd"), want: fs.ErrNotExist},
		{name: "a folder", program: folder, want: fs.ErrPermission},
		{name: "the longest line", program: program, args: []string{strings.Repeat("a", 8191-around)}},
		{name: "a line one longer", program: program, args: []string{strings.Repeat("a", 8192-around)}, want: syscall.E2BIG},
		// It counts twice, as it does in UTF-16, and has quotes around it.
		{name: "the longest line with an emoji", program: program, args: []string{strings.Repeat("a", 8191-around-4) + "\U0001f600"}},
		{name: "one longer with an emoji", program: program, args: []string{strings.Repeat("a", 8192-around-4) + "\U0001f600"}, want: syscall.E2BIG},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd, err := batchfile.Command(context.Background(), tc.program, tc.args)
			if !errors.Is(err, tc.want) || (cmd == nil) != (tc.want != nil) {
				t.Errorf("Command = %v, %v; want the error %v", cmd != nil, err, tc.want)
			}
		})
	}
}
