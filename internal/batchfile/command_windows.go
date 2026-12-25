package batchfile

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// longestLine is how many UTF-16 units cmd.exe takes in a command line. Of a
// longer one it runs nothing, and its exit code, 1, could be the program's.
const longestLine = 8191

// Command returns the command that runs the batch file program with args, as
// they are, and that the end of ctx kills. program is the name the file is
// started by (FileRun). The line is the CmdLine of the command's SysProcAttr,
// and a caller that sets others there has to keep it.
//
// The error is an UnsafeError when cmd.exe would act on the path or an
// argument (Check). It wraps fs.ErrNotExist or fs.ErrPermission when there is
// no such file to run (CheckFile), and is syscall.E2BIG when the line is longer
// than cmd.exe takes.
//
// The command starts cmd.exe itself. Left to start the batch file, Windows
// would run whatever program COMSPEC names, which need not read the line as
// cmd.exe does, and with none of the switches that commandLine sets.
func Command(ctx context.Context, program string, args []string) (*exec.Cmd, error) {
	if err := Check(program, args); err != nil {
		return nil, err
	}
	if err := CheckFile(program); err != nil {
		return nil, err
	}
	line := commandLine(program, args)
	units, err := windows.UTF16FromString(line)
	if err != nil {
		return nil, err
	}
	// The last unit is the NUL that ends the string.
	if len(units)-1 > longestLine {
		return nil, syscall.E2BIG
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, filepath.Join(system, "cmd.exe")) //nolint:gosec // G204: the system's own cmd.exe
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: line}
	return cmd, nil
}

// CheckFile returns why there is no file at path to read, if there is none.
// cmd.exe would run claude.cmd.bat for a claude.cmd that is missing, and gives
// an exit code of its own for one it cannot open.
func CheckFile(path string) error {
	file, err := os.Open(path) //nolint:gosec // G304: the program the caller is to run
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return fs.ErrPermission
	}
	return nil
}

// commandLine returns the command line that has cmd.exe run the batch file at
// path with args.
//
// Quotes keep cmd.exe from ending the path or an argument at a blank, a comma
// or any other character that Check lets through. With /s it takes off the
// first and the last quote on the line, which are there for that, and no
// others; without it, that depends on what is between them. With /d it does
// not first run the commands that the registry's AutoRun value may hold, and
// with /v:off it does not expand !name!, in quotes too, where the registry's
// DelayedExpansion value says to. A batch file can still switch that on for
// itself.
//
// An argument that is safe without quotes has none: a batch file that takes
// its arguments by number would see them, and %1 would be "agents", quotes and
// all.
func commandLine(path string, args []string) string {
	var line strings.Builder
	line.WriteString(`cmd.exe /d /v:off /s /c "` + quote(path))
	for _, arg := range args {
		if needsQuotes(arg) {
			arg = quote(arg)
		}
		line.WriteString(" " + arg)
	}
	line.WriteString(`"`)
	return line.String()
}

// needsQuotes reports whether cmd.exe or a program could read arg, without
// quotes around it, as anything but the one argument it is. It names what is
// known to be plain, so that whatever is not gets quotes.
//
// A backslash is plain, but not at the end. A batch file that takes arg by
// number can put quotes of its own around it, and a program then reads the
// closing one as a part of the text. In quotes, that backslash is doubled.
func needsQuotes(arg string) bool {
	return arg == "" || strings.HasSuffix(arg, `\`) || strings.ContainsFunc(arg, func(char rune) bool {
		letterOrDigit := 'a' <= char && char <= 'z' || 'A' <= char && char <= 'Z' || '0' <= char && char <= '9'
		return !letterOrDigit && !strings.ContainsRune(`-_.:/\`, char)
	})
}

// quote puts text, which holds no quote, in quotes as a Windows program reads
// them. A backslash right before the closing quote would make it a part of the
// text, so each one there is doubled.
func quote(text string) string {
	atEnd := len(text) - len(strings.TrimRight(text, `\`))
	return `"` + text + strings.Repeat(`\`, atEnd) + `"`
}
