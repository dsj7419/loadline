package batchfile

import (
	"errors"
	"fmt"
	"syscall"
)

// ErrUnsafe is what errors.Is finds in every UnsafeError.
var ErrUnsafe = errors.New("cmd.exe would act on a batch file's path or argument")

// UnsafeError is the refusal to run a batch file whose path or argument holds
// a character that cmd.exe would act on. Its text never repeats the argument,
// which can be a whole prompt.
type UnsafeError struct {
	// Program is the batch file, by the name it would have been started by.
	Program string
	// Arg is the index of the argument that holds Char, from 0, or -1 when
	// the path of Program does. The text counts arguments from 1.
	Arg int
	// Char is the first such character.
	Char rune
}

func (e *UnsafeError) Error() string {
	return Refusal(e.Program, e.Arg, e.Char)
}

// Is reports whether target is ErrUnsafe.
func (*UnsafeError) Is(target error) bool {
	return target == ErrUnsafe
}

// longestLine is how many UTF-16 units cmd.exe takes in a command line. Of a
// longer one it runs nothing, and its exit code, 1, could be the program's.
const longestLine = 8191

// LineError is the refusal to run a batch file with a command line longer than
// cmd.exe takes. errors.Is finds syscall.E2BIG in it.
type LineError struct {
	// Length is that of the line, in UTF-16 units.
	Length int
}

func (e *LineError) Error() string {
	return fmt.Sprintf("cmd.exe takes at most %d characters for a batch file, and this command line has %d", longestLine, e.Length)
}

// Unwrap returns syscall.E2BIG.
func (*LineError) Unwrap() error { return syscall.E2BIG }

// Check returns an UnsafeError when cmd.exe would act on a character in the
// path of the batch file program, or in one of args, on the command line that
// Command writes. program is the name the file is started by (FileRun).
//
// There the path is in quotes, and so is each argument that needs them, the
// quotes stay on, and an exclamation mark stands for itself. So this refuses
// less than package browser does, which leaves the line to os/exec: a blank, a
// bracket, a comma, an @ or a ! is safe here, in the path and in an argument.
//
// It holds for the line, and not for what the batch file does with it. One that
// switches delayed expansion on for itself loses the ! of an argument, as it
// does when a user types the command.
//
// A question mark matters in the path alone. No file's name holds one, so it
// is that of a \\?\ path, which cmd.exe cannot open.
func Check(program string, args []string) error {
	inPath := func(char rune) bool { return actsOnInLine(char) || char == '?' }
	if char, found := First(program, inPath); found {
		return &UnsafeError{Program: program, Arg: -1, Char: char}
	}
	for i, arg := range args {
		if char, found := First(arg, actsOnInLine); found {
			return &UnsafeError{Program: program, Arg: i, Char: char}
		}
	}
	return nil
}

// actsOnInLine reports whether cmd.exe acts on char on the line that Command
// writes: as ActsOn says, but for the !, which expands nothing with /v:off.
func actsOnInLine(char rune) bool {
	return char != '!' && ActsOn(char)
}
