// Package console is how a loadline command deals with whoever runs it: its
// streams, its flags, the question it asks before a change, and its exit code.
package console

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/dsj7419/loadline/internal/termtext"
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

// NewFlagSet returns the flag set of the command name, for Parse or ParseFlags
// to read. operands are what the usage says that the command takes besides
// flags.
func NewFlagSet(name string, stdio IO, operands ...string) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stdio.Err)
	flags.Usage = func() { _, _ = io.WriteString(flags.Output(), usage(flags, operands)) }
	return flags
}

// usage is written here because the flag package gives a flag one dash, and
// everything else that a user reads gives it two.
func usage(flags *flag.FlagSet, operands []string) string {
	var list strings.Builder
	flags.VisitAll(func(f *flag.Flag) {
		value, help := flag.UnquoteUsage(f)
		_, _ = fmt.Fprintf(&list, "  %s\n    \t%s\n", strings.TrimSpace("--"+f.Name+" "+value), help)
	})
	line := strings.Join(append([]string{"Usage: loadline", flags.Name()}, operands...), " ")
	if list.Len() == 0 {
		return line + "\n"
	}
	return line + " [flags]\n\n" + list.String()
}

// flagInError finds the flag that an error of the flag package names.
var flagInError = regexp.MustCompile(
	`^(flag provided but not defined: |flag needs an argument: |invalid (?:boolean )?value "(?:[^"\\]|\\.)*" for (?:flag )?)-`)

// Parse parses the flags in args. When the command should not go on, it returns
// false with the exit code: that of printing the usage to stdout when args ask
// for it, and 2 for a wrong flag, which stderr names before the usage.
func Parse(flags *flag.FlagSet, args []string, stdio IO) (int, bool) {
	var said strings.Builder
	flags.SetOutput(&said)
	err := flags.Parse(args)
	flags.SetOutput(stdio.Err)
	switch {
	case errors.Is(err, flag.ErrHelp):
		return PrintStdout(stdio, said.String()), false
	case err != nil:
		_, _ = io.WriteString(stdio.Err, flagInError.ReplaceAllString(said.String(), "${1}--"))
		return ExitUsage, false
	}
	return ExitOK, true
}

// ParseFlags is Parse for a command that takes flags alone: any other argument
// is a usage error too.
func ParseFlags(flags *flag.FlagSet, args []string, stdio IO) (int, bool) {
	if code, ok := Parse(flags, args, stdio); !ok {
		return code, false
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
		return Fail(stdio, fmt.Errorf("write output: %w", err))
	}
	return ExitOK
}

// Confirm reports whether to do what out has shown. Unless yes, it asks question
// and takes y or yes for an answer. If it is not to be done, Confirm says so: on
// out after any other answer, and otherwise in its error, as when ctx has ended.
func Confirm(ctx context.Context, out *Printer, in io.Reader, question string, yes bool) (bool, error) {
	if !yes {
		out.Printf("%s [y/N] ", question)
	}
	// Nobody can agree to what could not be shown.
	if err := out.Err(); err != nil {
		return false, fmt.Errorf("write output: %w", err)
	}
	var err error
	if !yes {
		yes, err = readYes(ctx, out, in)
	}
	switch {
	case ctx.Err() != nil:
		return false, errors.New("interrupted; none of this was done, so " + RunAgain)
	case err != nil:
		return false, fmt.Errorf("read the answer: %w", err)
	case !yes:
		out.Printf("None of this was done.\n")
	}
	return yes, nil
}

// readYes reports whether the next line of in is y or yes. It waits no longer than
// ctx. A read from a terminal or a pipe cannot be called off on every system, so
// one that still waits then is left to end with the process: a command that is
// interrupted reads nothing more.
func readYes(ctx context.Context, out *Printer, in io.Reader) (bool, error) {
	var line string
	var err error
	read := make(chan struct{})
	go func() {
		defer close(read)
		line, err = bufio.NewReader(in).ReadString('\n')
	}()
	select {
	case <-ctx.Done():
		out.Printf("\n")
		return false, nil
	case <-read:
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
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
	_, _ = fmt.Fprintf(stdio.Err, "loadline: %s\n", termtext.Error(err))
	return ExitFailure
}

// Warn prints err to stderr as a warning, for a command that goes on.
func Warn(stdio IO, err error) {
	_, _ = fmt.Fprintf(stdio.Err, "loadline: warning: %s\n", termtext.Error(err))
}
