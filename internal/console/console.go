// Package console is how a loadline command deals with whoever runs it: its
// streams, its flags, the question it asks before a change, and its exit code.
package console

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
)

// IO carries the standard streams a command reads from and writes to.
type IO struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

// Process exit codes. ExitUsage is for a wrong command line, ExitFailure for
// any other failure.
const (
	ExitOK      = 0
	ExitFailure = 1
	ExitUsage   = 2
)

// NewFlagSet returns the flag set of the command name, which writes its
// errors and its usage to stderr. A command without flags is used by its name
// alone.
func NewFlagSet(name string, stdio IO) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stdio.Err)
	flags.Usage = func() {
		hasFlags := false
		flags.VisitAll(func(*flag.Flag) { hasFlags = true })
		if !hasFlags {
			_, _ = fmt.Fprintf(stdio.Err, "Usage: loadline %s\n", name)
			return
		}
		_, _ = fmt.Fprintf(stdio.Err, "Usage: loadline %s [flags]\n\n", name)
		flags.PrintDefaults()
	}
	return flags
}

// ParseFlags parses args, and when the command should not go on, returns
// false with the exit code: 0 after -h, 2 for a usage error, which is
// followed by the usage, as the flag package does for a flag it does not
// know.
func ParseFlags(flags *flag.FlagSet, args []string) (int, bool) {
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK, false
		}
		return ExitUsage, false
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(flags.Output(), "loadline %s: unexpected argument %q\n", flags.Name(), flags.Arg(0))
		flags.Usage()
		return ExitUsage, false
	}
	return ExitOK, true
}

// IsSet reports whether the command line gives the flag name, even with its
// default value.
func IsSet(flags *flag.FlagSet, name string) bool {
	set := false
	flags.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// Printer writes to w and keeps the first error, so a command can print
// freely and check once.
type Printer struct {
	w       io.Writer
	failure error
}

// NewPrinter returns a Printer that writes to w without buffering.
func NewPrinter(w io.Writer) *Printer { return &Printer{w: w} }

func (p *Printer) Write(b []byte) (int, error) {
	if p.failure != nil {
		return 0, p.failure
	}
	n, err := p.w.Write(b)
	p.failure = err
	return n, err
}

// Err returns the first error of a write, or nil.
func (p *Printer) Err() error { return p.failure }

// Printf formats as fmt.Printf does; Err and Exit report a failed write.
func (p *Printer) Printf(format string, args ...any) {
	_, _ = fmt.Fprintf(p, format, args...)
}

// Exit returns code, or a failure when output could not be written.
func (p *Printer) Exit(stdio IO, code int) int {
	if p.failure != nil {
		return Fail(stdio, fmt.Errorf("write output: %w", p.failure))
	}
	return code
}

// PrintStdout writes text to stdout and maps a failed write to exit code 1.
func PrintStdout(stdio IO, text string) int {
	if _, err := io.WriteString(stdio.Out, text); err != nil {
		_, _ = fmt.Fprintf(stdio.Err, "loadline: write output: %v\n", err)
		return ExitFailure
	}
	return ExitOK
}

// Confirm asks question and reports whether the answer was y or yes.
func Confirm(out *Printer, in io.Reader, question string) (bool, error) {
	out.Printf("%s [y/N] ", question)
	if err := out.Err(); err != nil {
		return false, fmt.Errorf("write output: %w", err)
	}
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, fmt.Errorf("read the answer: %w", err)
	}
	if !strings.HasSuffix(line, "\n") {
		out.Printf("\n")
	}
	answer := strings.TrimSpace(line)
	return strings.EqualFold(answer, "y") || strings.EqualFold(answer, "yes"), nil
}

// RunAgain is what to do about a command that was interrupted.
const RunAgain = "run the command again"

// Fail prints err to stderr and returns the exit code to end with.
func Fail(stdio IO, err error) int {
	_, _ = fmt.Fprintf(stdio.Err, "loadline: %v\n", err)
	return ExitFailure
}
