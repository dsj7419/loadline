package foreground

import "errors"

// ErrUnsafeBatch is what errors.Is finds in every BatchError.
var ErrUnsafeBatch = errors.New("cmd.exe would act on a batch file's path or argument")

// BatchError is the refusal to run a batch file whose path or argument holds a
// character that cmd.exe would act on.
type BatchError struct {
	Program string
	Arg     int
	Char    rune
}

func (*BatchError) Error() string { return ErrUnsafeBatch.Error() }

func checkBatch(_, _ string, _ []string) error { return nil }

// WorkDirError is the refusal to run a batch file from a working folder that
// cmd.exe cannot work in.
type WorkDirError struct{ Dir string }

func (*WorkDirError) Error() string { return "cmd.exe cannot work in the working folder" }
