package foreground

import (
	"errors"
	"fmt"

	"github.com/dsj7419/loadline/internal/batchfile"
	"github.com/dsj7419/loadline/internal/termtext"
)

// ErrUnsafeBatch is what errors.Is finds in every BatchError.
var ErrUnsafeBatch = errors.New("cmd.exe would act on a batch file's path or argument")

// BatchError is the refusal to run a batch file whose path or argument holds a
// character that cmd.exe would act on. Its text never repeats the argument,
// which can be a whole prompt.
type BatchError struct {
	// Program is the batch file, by the name it would have been started by.
	Program string
	// Arg is the index of the argument that holds Char, from 0, or -1 when
	// the path of Program does. The text counts arguments from 1.
	Arg int
	// Char is the first such character.
	Char rune
}

func (e *BatchError) Error() string {
	return batchfile.Refusal(e.Program, e.Arg, e.Char)
}

// Is reports whether target is ErrUnsafeBatch.
func (*BatchError) Is(target error) bool {
	return target == ErrUnsafeBatch
}

// WorkDirError is the refusal to run a batch file from a working folder that
// cmd.exe cannot work in. cmd.exe would run it in the Windows folder instead,
// where the program would do its work in the wrong place.
type WorkDirError struct {
	// Dir is the working folder.
	Dir string
}

func (e *WorkDirError) Error() string {
	return fmt.Sprintf("cmd.exe, which runs batch files, cannot work in %s; go to that folder by a drive letter (a network share can be mapped to one), or use a claude that is a program and not a batch file",
		termtext.Escape(e.Dir))
}

// checkBatch returns a BatchError when program is a batch file, on the system
// that goos names, and cmd.exe would act on a character in its path or in one
// of args. program is the name the file is started by (nameToStart).
//
// Every part of the command line is in quotes, and the quotes stay on
// (batchLine). So this refuses less than package launch does, which leaves the
// line to os/exec: a blank, a bracket, a comma or an @ is safe here, in the
// path and in an argument.
//
// A question mark matters in the path alone. No file's name holds one, so it
// is that of a \\?\ path, which cmd.exe cannot open.
func checkBatch(goos, program string, args []string) error {
	if goos != "windows" || !batchfile.Is(program) {
		return nil
	}
	inPath := func(char rune) bool { return batchfile.ActsOn(char) || char == '?' }
	if char, found := batchfile.First(program, inPath); found {
		return &BatchError{Program: program, Arg: -1, Char: char}
	}
	for i, arg := range args {
		if char, found := batchfile.First(arg, batchfile.ActsOn); found {
			return &BatchError{Program: program, Arg: i, Char: char}
		}
	}
	return nil
}
