package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/wire"
)

// serverHealthTimeout bounds each check that a server answers, off the
// hooks' hot path: a server on a busy computer, or one shutting down or
// starting, may take longer than a hook can wait. Tests replace it.
var serverHealthTimeout = 2 * time.Second

// serverHTTP sends the requests of status and open. Nil means forward's own
// client. Tests replace it.
var serverHTTP *http.Client

// runStopCommand asks the server on the configured port, or on --port, to
// stop, and waits until it has. It exits 0 once the server has stopped or
// when none runs, and 1, saying what to do, otherwise.
func runStopCommand(ctx context.Context, args []string, stdio IO) int {
	flags := newFlagSet("stop", stdio)
	port := flags.Int("port", 0, "stop the server on `port` (default from the Loadline config)")
	if code, ok := parseFlags(flags, args); !ok {
		return code
	}
	if isSet(flags, "port") {
		if err := config.ValidatePort(*port); err != nil {
			_, _ = fmt.Fprintf(stdio.Err, "loadline stop: --port: %v\n", err)
			return exitUsage
		}
	}

	paths, err := config.DefaultPaths()
	if err != nil {
		return fail(stdio, err)
	}
	if *port == 0 {
		// Without a home directory, Load refuses only a config that names a
		// folder from home, and says so.
		home, _ := os.UserHomeDir()
		cfg, err := loadConfigFile(paths.ConfigFile, home)
		if err != nil {
			return fail(stdio, err)
		}
		*port = cfg.Port
	}
	// Read, never created: a server started later would take a token that
	// no hook holds. Without one, a server that answers is another
	// installation's.
	tok, err := token.Read(paths.TokenFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fail(stdio, err)
	}

	client := forward.Client{BaseURL: wire.BaseURL(*port), Token: tok, HealthTimeout: serverHealthTimeout}
	outcome := stopServer(ctx, client, nil)
	if code, handled := stopOutcomeFailure(stdio, *port, outcome); handled {
		return code
	}
	if outcome.Kind == serverctl.Stopped {
		return printStdout(stdio, fmt.Sprintf("Stopped the Loadline server on port %d. A running Claude Code session starts it again within 30 seconds.\n", *port))
	}
	return printStdout(stdio, noServerMessage(*port, paths.ServerLock))
}

// stopOutcomeFailure handles the outcomes of a stop that are neither a clean
// stop nor no server: it writes the reason and returns the exit code and true.
// For Stopped and NoServer it returns false, which the caller reports in its
// own words. rotate shares these five cases with loadline stop.
func stopOutcomeFailure(stdio IO, port int, outcome serverctl.Outcome) (code int, handled bool) {
	switch outcome.Kind {
	case serverctl.Stopped, serverctl.NoServer:
		return 0, false
	case serverctl.CannotAsk:
		_, _ = io.WriteString(stdio.Err, oldServerInstruction(runtime.GOOS, port))
		return exitFailure, true
	case serverctl.NotOurs:
		return fail(stdio, notOursError(port)), true
	case serverctl.StillRunning:
		return fail(stdio, fmt.Errorf("%w; run loadline stop again in a moment", stillRunningError(port, outcome))), true
	case serverctl.Unwatched:
		return fail(stdio, unwatchedError(port, outcome.PID)), true
	default:
		return fail(stdio, fmt.Errorf("stop the server on port %d: %w; run loadline doctor to check the server", port, outcome.Err)), true
	}
}

// noServerMessage says that no server runs on port, and names the one on
// another port that holds the data directory, as recorded at lockPath, if
// any: while it runs, none starts on port. One recorded on port itself does
// not answer, so the message names its process. That may be another program's
// by now, as History.Recorded tells, so the user is to look first. It goes by
// the record without checking who else the data directory lets in: whoever
// could plant one there could replace the binary that every hook runs.
func noServerMessage(port int, lockPath string) string {
	holder, runs := historyAt(lockPath).Recorded()
	switch {
	case !runs:
		return fmt.Sprintf("No Loadline server is running on port %d.\n", port)
	case holder.Port == port:
		return fmt.Sprintf("No Loadline server answers on port %d.\n"+
			"The data directory's record names process %d as the server there, which may be starting or stopping. "+
			"If that is a loadline process and still runs in a moment, end it, and a running session starts the next server.\n", port, holder.PID)
	default:
		return fmt.Sprintf("No Loadline server is running on port %d.\n"+
			"The Loadline server on port %d holds the data directory; stop it with loadline stop --port %d.\n", port, holder.Port, holder.Port)
	}
}

// unwatchedError says that the server on port went silent, but that its
// process pid could not be watched.
func unwatchedError(port, pid int) error {
	return fmt.Errorf("the server on port %d stopped answering, but its process %d could not be watched to see it exit; "+
		"run loadline doctor to check the server", port, pid)
}

// notOursError says that the server on port refused this installation's
// token.
func notOursError(port int) error {
	return fmt.Errorf("the server on port %d did not take this installation's token: it belongs to another installation, and was left running", port)
}

// stillRunningError says what of the server on port outlasted the wait.
func stillRunningError(port int, outcome serverctl.Outcome) error {
	if outcome.Answering {
		return fmt.Errorf("the server on port %d was asked to stop, but still answers after %v", port, stopWait)
	}
	return fmt.Errorf("the server on port %d was asked to stop, but its process %d still runs after %v", port, outcome.PID, stopWait)
}

// oldServerInstruction says how to end, once, a server on port that cannot
// be asked to stop, as one from before 0.1.1 cannot, and then start the new
// one. Loadline never ends a process itself. Such a server may run from any
// folder: 0.1.0's open and serve start the binary the user ran, often the
// one in the download's folder, not the one install puts in bin. Each line
// says what it did.
//
// On Windows a server that a hook started has no console, and gets no
// signal, so the line ends the process. It goes by the port, which one
// process alone listens on, and by the process's name, so that it ends
// nothing that is not Loadline's: install has just had a Loadline server's
// answer from that port. Its name is the one it started with, whatever an
// upgrade renamed its binary to since. Elsewhere the line goes by the
// command line, and ends every loadline serve of the user's, as it says:
// not every Linux comes with a tool that tells which process listens on a
// port. It keeps to the user's own processes, which pkill run as root would
// not. pkill matches the arguments joined by blanks, with no boundary
// between them, and an absolute path may hold blanks, so the pattern takes
// a command line that is loadline serve, one whose first word is a path
// ending in /loadline followed by serve, and any that starts with a / and
// has /loadline serve further on. A command run from PATH or by a relative
// path is therefore taken only when it is loadline serve itself, and make -C
// ~/src/loadline serve is left alone; but one run by an absolute path, as a
// script is through its shebang, is taken when a later argument ends in
// /loadline and the next is serve, as /usr/bin/vim notes/loadline serve is.
// The line says it may end such a process.
func oldServerInstruction(goos string, port int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "The Loadline server on port %d is from an earlier version, which cannot be asked to stop.\n", port)
	if goos == "windows" {
		fmt.Fprintf(&b, "End it once, in PowerShell:\n"+
			"  $server = Get-NetTCPConnection -State Listen -LocalPort %d -ErrorAction SilentlyContinue | "+
			"ForEach-Object { Get-Process -Id $_.OwningProcess } | Where-Object { $_.ProcessName -like 'loadline*' }; "+
			"if ($server) { $server | Stop-Process -PassThru } else { 'Nothing was ended: no Loadline server listens on port %d.' }\n",
			port, port)
	} else {
		b.WriteString("End it once; this ends every loadline serve that runs as you, wherever it was started from, " +
			"and may also end another process of yours whose command line names loadline serve:\n" +
			"  pkill -u \"$(id -u)\" -f '^([^ ]*/|/.*/)?loadline serve( |$)' && echo 'Ended the Loadline server.' || echo 'Nothing was ended: no loadline serve runs as you.'\n")
	}
	b.WriteString("Then start the new one:\n  loadline open\n")
	return b.String()
}
