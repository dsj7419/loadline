package accountsetup

import (
	"encoding/gob"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"testing"

	"github.com/dsj7419/loadline/internal/hermetictest"
)

// callVar names the file in which a copy of the test binary under claude's name
// writes how it was called, and exitVar the exit code that it then gives. Where
// repeatVar is set, it repeats its input on both outputs, as no claude should.
const (
	callVar   = "LOADLINE_TEST_CALL"
	exitVar   = "LOADLINE_TEST_EXIT"
	repeatVar = "LOADLINE_TEST_REPEAT"
)

func TestMain(m *testing.M) {
	if path := os.Getenv(callVar); path != "" && hermetictest.AsClaude() {
		code, err := answer(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "stand-in for claude:", err)
			code = answerFailed
		}
		os.Exit(code)
	}
	hermetictest.StandIn()
	sealed, err := hermetictest.Seal()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(sealed.Finish(m.Run()))
}

// answerFailed is the stand-in's exit code when it could not do its part. No
// test asks for this one.
const answerFailed = 99

// call is how the stand-in for claude was called: all that a program gets from
// whoever starts it.
type call struct {
	Exe       string
	Args, Env []string
	WorkDir   string
	Stdin     string
}

// answer writes how this process was called to the new file at path, and
// returns the exit code it was asked for.
func answer(path string) (code int, err error) {
	c := call{Args: os.Args[1:], Env: os.Environ()}
	if c.Exe, err = os.Executable(); err != nil {
		return 0, err
	}
	if c.WorkDir, err = os.Getwd(); err != nil {
		return 0, err
	}
	input, err := io.ReadAll(os.Stdin)
	if err != nil {
		return 0, err
	}
	c.Stdin = string(input)
	if os.Getenv(repeatVar) != "" {
		_, _ = os.Stdout.Write(input)
		_, _ = os.Stderr.Write(input)
	}
	// A second run for the same file must not pass for the first.
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G703: a file of the test's own
	if err != nil {
		return 0, err
	}
	if err := errors.Join(gob.NewEncoder(file).Encode(c), file.Close()); err != nil {
		return 0, err
	}
	// Exit codes have 32 bits on Windows.
	asked, err := strconv.ParseUint(os.Getenv(exitVar), 10, 32)
	return int(asked), err
}

// readCall returns what the stand-in wrote to path. It ends the test when it
// did not run.
func readCall(t *testing.T, path string) call {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("claude did not run: %v", err)
	}
	defer func() { _ = file.Close() }()
	var c call
	if err := gob.NewDecoder(file).Decode(&c); err != nil {
		t.Fatal(err)
	}
	return c
}
