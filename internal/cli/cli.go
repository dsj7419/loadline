// Package cli implements the loadline command line.
package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/dsj7419/loadline/internal/config"
)

// Version is the release version. The build stamps it with
// -ldflags "-X github.com/dsj7419/loadline/internal/cli.Version=<version>".
var Version = "dev"

// IO carries the standard streams a command reads from and writes to.
type IO struct {
	In  io.Reader
	Out io.Writer
	Err io.Writer
}

const (
	exitOK      = 0
	exitFailure = 1
	exitUsage   = 2
)

const usage = `Usage: loadline <command>

Commands:
  start      Run claude on the account this folder is assigned to
  serve      Run the dashboard server for this machine's sessions
  status     Summarize accounts and sessions from the running server
  open       Open the dashboard in the browser, starting the server if need be
  stop       Stop the running server
  hook       Forward the Claude Code hook event on stdin; prints nothing
  tap        Pass a status line's input through and forward it
  install    Wire Loadline into Claude Code's settings
  uninstall  Remove Loadline from Claude Code's settings
  token      Change the ingest token and end every dashboard sign-in (token rotate)
  doctor     Check the setup, the server and the feeds that reach it
  accounts   Add, list or remove Claude Code accounts that share your main one's files
  shell-init Print a claude wrapper for bash or zsh to add to a shell profile
  version    Print the version
  help       Show this help
`

// Run executes the command named by args[0] and returns the process exit
// code: 0 on success, 1 on failure and 2 for a usage error. That of start is
// claude's, or one that says why claude did not run. Every command takes its
// default port, the paths of Loadline's files and the folder that the check of
// the data directory trusts from platform, which main fixes.
func Run(ctx context.Context, args []string, stdio IO, platform config.Platform) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stdio.Err, usage)
		return exitUsage
	}

	switch args[0] {
	case "start":
		return runStart(ctx, args[1:], stdio, platform)
	case "serve":
		return RunServe(ctx, args[1:], stdio, platform)
	case "status":
		return runStatusCommand(ctx, args[1:], stdio, platform)
	case "open":
		return runOpenCommand(ctx, args[1:], stdio, platform)
	case "stop":
		return runStopCommand(ctx, args[1:], stdio, platform)
	case "hook":
		return runHookCommand(ctx, stdio, platform)
	case "tap":
		return runTapCommand(ctx, args[1:], stdio, platform)
	case "install":
		return runInstall(ctx, args[1:], stdio, platform)
	case "uninstall":
		return runUninstall(ctx, args[1:], stdio, platform)
	case "token":
		return runToken(ctx, args[1:], stdio, platform)
	case "doctor":
		return runDoctor(ctx, args[1:], stdio, platform)
	case "accounts":
		return runAccounts(ctx, args[1:], stdio, platform)
	case "shell-init":
		return runShellInit(args[1:], stdio)
	case "version":
		return runVersionCommand(args[1:], stdio)
	case "help", "-h", "--help":
		return runHelp(stdio)
	default:
		_, _ = fmt.Fprintf(stdio.Err, "loadline: unknown command %q\n\n%s", args[0], usage)
		return exitUsage
	}
}

// runVersionCommand prints the version. It takes no arguments.
func runVersionCommand(args []string, stdio IO) int {
	if code, ok := parseFlags(newFlagSet("version", stdio), args); !ok {
		return code
	}
	return printStdout(stdio, "loadline "+Version+"\n")
}

// runHelp prints the usage, whatever follows help on the command line.
func runHelp(stdio IO) int { return printStdout(stdio, usage) }

// printStdout writes text to stdout and maps a failed write to exit code 1.
func printStdout(stdio IO, text string) int {
	if _, err := io.WriteString(stdio.Out, text); err != nil {
		_, _ = fmt.Fprintf(stdio.Err, "loadline: write output: %v\n", err)
		return exitFailure
	}
	return exitOK
}
