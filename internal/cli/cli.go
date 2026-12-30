// Package cli implements the loadline command line.
package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/dsj7419/loadline/internal/accountcmd"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/relay"
)

// Version is the release version. The build stamps it with
// -ldflags "-X github.com/dsj7419/loadline/internal/cli.Version=<version>".
var Version = "dev"

const usage = `Usage: loadline <command>

Commands:
  start       Run claude on the account this folder is assigned to
  serve       Run the dashboard server for this machine's sessions
  status      Summarize accounts and sessions from the running server
  open        Open the dashboard in the browser, starting the server if need be
  stop        Stop the running server
  hook        Forward the Claude Code hook event on stdin; prints nothing
  tap         Pass a status line's input through and forward it
  install     Wire Loadline into Claude Code's settings
  uninstall   Remove Loadline from Claude Code's settings
  token       Change the ingest token and end every dashboard sign-in (token rotate)
  doctor      Check the setup, the server and the feeds that reach it
  accounts    Add, list or remove Claude Code accounts that share your main one's files
  shell-init  Print a claude wrapper for bash or zsh to add to a shell profile
  version     Print the version
  help        Show this help
`

// Run executes the command named by args[0] and returns the process exit
// code: 0 on success, 1 on failure and 2 for a usage error. That of start is
// claude's, or one that says why claude did not run. Every command takes its
// default port, the paths of Loadline's files and the folder that the check of
// the data directory trusts from platform, which main fixes.
func Run(ctx context.Context, args []string, stdio console.IO, platform config.Platform) int {
	if len(args) == 0 {
		_, _ = io.WriteString(stdio.Err, usage)
		return console.ExitUsage
	}

	switch args[0] {
	case "start":
		return accountcmd.RunStart(ctx, args[1:], stdio, platform)
	case "serve":
		return RunServe(ctx, args[1:], stdio, platform)
	case "status":
		return runStatusCommand(ctx, args[1:], stdio, platform)
	case "open":
		return runOpenCommand(ctx, args[1:], stdio, platform)
	case "stop":
		return runStopCommand(ctx, args[1:], stdio, platform)
	case "hook":
		return relay.RunHookCommand(ctx, args[1:], stdio, platform)
	case "tap":
		return relay.RunTapCommand(ctx, args[1:], stdio, platform)
	case "install":
		return runInstall(ctx, args[1:], stdio, platform)
	case "uninstall":
		return runUninstall(ctx, args[1:], stdio, platform)
	case "token":
		return runToken(ctx, args[1:], stdio, platform)
	case "doctor":
		return runDoctor(ctx, args[1:], stdio, platform)
	case "accounts":
		return accountcmd.RunAccounts(ctx, args[1:], stdio, platform)
	case "shell-init":
		return accountcmd.RunShellInit(args[1:], stdio)
	case "version":
		return runVersionCommand(args[1:], stdio)
	case "help", "-h", "--help":
		return runHelp(stdio)
	default:
		_, _ = fmt.Fprintf(stdio.Err, "loadline: unknown command %q\n\n%s", args[0], usage)
		return console.ExitUsage
	}
}

// runVersionCommand prints the version. It takes no arguments.
func runVersionCommand(args []string, stdio console.IO) int {
	if code, ok := console.ParseFlags(console.NewFlagSet("version", stdio), args, stdio); !ok {
		return code
	}
	return console.PrintStdout(stdio, "loadline "+Version+"\n")
}

// runHelp prints the usage, whatever follows help on the command line.
func runHelp(stdio console.IO) int { return console.PrintStdout(stdio, usage) }
