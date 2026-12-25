package foreground

import (
	"fmt"

	"github.com/dsj7419/loadline/internal/batchfile"
	"github.com/dsj7419/loadline/internal/termtext"
)

// ErrUnsafeBatch is what errors.Is finds in every BatchError.
var ErrUnsafeBatch = batchfile.ErrUnsafe

// BatchError is the refusal to run a batch file whose path or argument holds a
// character that cmd.exe would act on.
type BatchError = batchfile.UnsafeError

// BatchLineError is the refusal to run a batch file with a command line longer
// than cmd.exe takes.
type BatchLineError = batchfile.LineError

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
func checkBatch(goos, program string, args []string) error {
	if goos != "windows" || !batchfile.Is(program) {
		return nil
	}
	return batchfile.Check(program, args)
}
