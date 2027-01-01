package console_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/dsj7419/loadline/internal/console"
)

var errGone = errors.New("the terminal is gone")

// failsAt fails one write, the nth, and takes those before and after it.
type failsAt struct {
	bytes.Buffer
	nth int
}

func (w *failsAt) Write(p []byte) (int, error) {
	w.nth--
	if w.nth == 0 {
		return 0, errGone
	}
	return w.Buffer.Write(p)
}

func TestParseFlags_SaysHowACommandEnds(t *testing.T) {
	const usage = "Usage: loadline serve [flags]\n\n" +
		"  --demo\n    \tshow made-up sessions\n" +
		"  --port number\n    \tthe number of the port to listen on\n"
	for name, tt := range map[string]struct {
		args    []string
		code    int
		goesOn  bool
		portSet bool
		stdout  string
		stderr  string
	}{
		"no argument":              {nil, console.ExitOK, true, false, "", ""},
		"a flag it knows":          {[]string{"--demo"}, console.ExitOK, true, false, "", ""},
		"a flag given its default": {[]string{"--port", "0"}, console.ExitOK, true, true, "", ""},
		"-h":                       {[]string{"-h"}, console.ExitOK, false, false, usage, ""},
		"--help after a flag":      {[]string{"--demo", "--help"}, console.ExitOK, false, false, usage, ""},
		"an unknown flag":          {[]string{"--prot", "1"}, console.ExitUsage, false, false, "", "flag provided but not defined: --prot\n" + usage},
		"a flag without its value": {[]string{"--port"}, console.ExitUsage, false, false, "", "flag needs an argument: --port\n" + usage},
		"a value of a wrong kind": {
			[]string{"--port", `a" for flag -b`},
			console.ExitUsage, false, false, "",
			`invalid value "a\" for flag -b" for flag --port: parse error` + "\n" + usage,
		},
		"a wrong value for a switch": {
			[]string{"--demo=maybe"},
			console.ExitUsage, false, false, "",
			`invalid boolean value "maybe" for --demo: parse error` + "\n" + usage,
		},
		"an extra argument": {[]string{"now"}, console.ExitUsage, false, false, "", "loadline serve: unexpected argument \"now\"\n" + usage},
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			stdio := console.IO{Out: &stdout, Err: &stderr}
			flags := console.NewFlagSet("serve", stdio)
			flags.Bool("demo", false, "show made-up sessions")
			flags.Int("port", 0, "the `number` of the port to listen on")

			code, goesOn := console.ParseFlags(flags, tt.args, stdio)

			if code != tt.code || goesOn != tt.goesOn {
				t.Errorf("code %d, goes on %t; want %d, %t", code, goesOn, tt.code, tt.goesOn)
			}
			if got := console.IsSet(flags, "port"); got != tt.portSet {
				t.Errorf("port is set: %t, want %t", got, tt.portSet)
			}
			if got := stdout.String(); got != tt.stdout {
				t.Errorf("stdout:\n%s\nwant:\n%s", got, tt.stdout)
			}
			if got := stderr.String(); got != tt.stderr {
				t.Errorf("stderr:\n%s\nwant:\n%s", got, tt.stderr)
			}
		})
	}
}

func TestConfirm_TakesOnlyYAndYesForYes(t *testing.T) {
	const asked = "Apply these changes? [y/N] "
	for answer, want := range map[string]struct {
		yes  bool
		said string
	}{
		"y\n":           {true, asked},
		"Y\n":           {true, asked},
		"yes\n":         {true, asked},
		"YeS\r\n":       {true, asked},
		" \tyes \n":     {true, asked},
		"y":             {true, asked + "\n"},
		"":              {false, asked + "\n"},
		"\n":            {false, asked},
		"n\n":           {false, asked},
		"ye\n":          {false, asked},
		"yep\n":         {false, asked},
		"yes, but no\n": {false, asked},
	} {
		t.Run(fmt.Sprintf("%q", answer), func(t *testing.T) {
			var out bytes.Buffer

			yes, err := console.Confirm(console.NewPrinter(&out), strings.NewReader(answer), "Apply these changes?")

			if yes != want.yes || err != nil {
				t.Errorf("confirm = %t, %v; want %t and no error", yes, err, want.yes)
			}
			if got := out.String(); got != want.said {
				t.Errorf("stdout %q, want %q", got, want.said)
			}
		})
	}
}

func TestConfirm_IsNeverAYesWhenItCannotAskOrRead(t *testing.T) {
	for name, tt := range map[string]struct {
		out  io.Writer
		in   io.Reader
		want string
	}{
		"the question cannot be shown": {&failsAt{nth: 1}, strings.NewReader("yes\n"), "write output: the terminal is gone"},
		"the answer cannot be read":    {io.Discard, iotest.ErrReader(errGone), "read the answer: the terminal is gone"},
		"the answer breaks off":        {io.Discard, io.MultiReader(strings.NewReader("yes"), iotest.ErrReader(errGone)), "read the answer: the terminal is gone"},
	} {
		t.Run(name, func(t *testing.T) {
			yes, err := console.Confirm(console.NewPrinter(tt.out), tt.in, "Apply these changes?")

			if yes || err == nil || err.Error() != tt.want {
				t.Errorf("confirm = %t, %v; want no yes and %q", yes, err, tt.want)
			}
		})
	}
}

func TestFailAndWarn_PrintNamesAsText(t *testing.T) {
	err := fmt.Errorf("install: %w", errors.Join(errors.New("a\u202eb\nc is in use"), errGone))
	const text = "install: ab c is in use\nthe terminal is gone\n"
	var stderr bytes.Buffer
	stdio := console.IO{Err: &stderr}

	code := console.Fail(stdio, err)
	console.Warn(stdio, err)

	if want := "loadline: " + text + "loadline: warning: " + text; code != console.ExitFailure || stderr.String() != want {
		t.Errorf("Fail = %d, and with Warn printed %+q; want %d and %+q", code, stderr.String(), console.ExitFailure, want)
	}
}

// Output with a gap in it would read as if it were whole.
func TestPrinter_StopsAtTheFirstError(t *testing.T) {
	w := &failsAt{nth: 2}
	out := console.NewPrinter(w)
	var stderr bytes.Buffer
	stdio := console.IO{Err: &stderr}

	out.Printf("one\n")
	if code := out.Exit(stdio, console.ExitUsage); code != console.ExitUsage || out.Err() != nil || stderr.String() != "" {
		t.Errorf("before the error: exit = %d, err %v, stderr %q; want %d and neither", code, out.Err(), stderr.String(), console.ExitUsage)
	}
	out.Printf("two\n")
	out.Printf("three\n")

	if got := w.String(); got != "one\n" {
		t.Errorf("written %q, want nothing after the error", got)
	}
	if err := out.Err(); !errors.Is(err, errGone) {
		t.Errorf("err = %v, want %v", err, errGone)
	}
	if code := out.Exit(stdio, console.ExitOK); code != console.ExitFailure {
		t.Errorf("exit = %d, want %d", code, console.ExitFailure)
	}
	if got, want := stderr.String(), "loadline: write output: the terminal is gone\n"; got != want {
		t.Errorf("stderr %q, want %q", got, want)
	}
}
