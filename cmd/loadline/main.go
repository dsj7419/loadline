// Command loadline shows every running Claude Code session on this machine in
// a live dashboard served on the loopback interface.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
)

// defaultPort is the loopback port the dashboard and ingest endpoint listen
// on. This is the one place in the product code that names it: main passes it,
// with where Loadline keeps its files, to every command as a config.Platform.
const defaultPort = 8289

// trustFrom is set only by the build of the upgrade test, with -ldflags.
var trustFrom string

func main() {
	os.Exit(run())
}

// run exists so the signal context is released before os.Exit, which skips
// deferred calls.
func run() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	platform := config.Platform{Port: defaultPort, Paths: config.DefaultPaths, TrustFrom: trustFrom}
	return cli.Run(ctx, os.Args[1:], console.IO{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}, platform)
}
