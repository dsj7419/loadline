package cli

import (
	"context"
	"fmt"
	"net"
	"runtime"
	"time"

	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/timer"
	"github.com/dsj7419/loadline/internal/wire"
)

// handoverStartWait bounds the wait for the server a hand-over starts to
// answer: it may first wait out the lock on the history, which the server
// before it lets go of last. Tests shorten it.
var handoverStartWait = lockWait + serverStartWait

const (
	// asideSettleBudget bounds how long install keeps trying to remove the
	// binaries earlier upgrades moved aside after a hand-over: the server
	// that ran one has exited, but a scanner may hold its binary a moment
	// longer.
	asideSettleBudget = 500 * time.Millisecond
	// maxAsideSettleDelay caps the pause between those tries.
	maxAsideSettleDelay = 50 * time.Millisecond
)

// handoverOptions is what a hand-over takes.
type handoverOptions struct {
	// port is the configured port, which the hooks start the server on.
	port int
	// token is the installation's.
	token []byte
	// exe is the installed binary, which the new server runs.
	exe string
	// lockPath is the history's lock, whose holder records the port it
	// serves.
	lockPath string
	// replaced says install has just replaced exe, which a server already
	// running does not run.
	replaced bool
	// cannotStart is why the new server would not start, when install knows
	// that it would not. Then no server is stopped.
	cannotStart error
	// spawn starts the new server. Nil means launch.SpawnDetached.
	spawn func(exe string, args ...string) error
	// after schedules the waits. Nil means wall-clock timers.
	after timer.AfterFunc
	// elevated says install runs elevated, as from an administrator's
	// shell.
	elevated bool
}

// handOver hands the running server over to the server the hooks start: one
// that runs the installed binary, on the configured port. Until it exits, a
// server keeps the binary it started from and the port it listens on, and
// while sessions keep it busy it never exits. So handOver asks the one
// serverToStop names, if any, to stop. It waits until that server's process
// is gone, and starts the new one itself: only a session's start starts one,
// and OpenTelemetry posts sent in the gap would be lost. That server waits
// for the lock on the history, which covers the old one's last writes.
//
// Install elevated, it stops the old server but starts none: a server it
// started would run elevated for as long as it lived, and it runs the
// claude a config the user can write names. A server that cannot be asked,
// as one from 0.1.0 cannot, gets the line that ends it once; Loadline never
// ends a process itself. A server that does not take the installation's
// token is left alone, and so is any server while the new one could not
// start (cannotStart). What fails is returned, saying what to run: the
// settings and the binary are in place by then. A demo that took the port
// meanwhile is such a failure, as it leaves no server running. That a ctx
// has ended before a server stopped is returned too: it cuts every question
// to a server short, and one that runs then looks like none. stoppedOld
// reports that the old server stopped answering, so that the binary it ran
// is about to be let go of.
//
// A server whose process Windows will not let be watched counts as stopped
// once it is silent: the new server's wait for the lock on the history
// covers whatever it still writes.
func handOver(ctx context.Context, out *console.Printer, o handoverOptions) (stoppedOld bool, err error) {
	client := forward.Client{BaseURL: wire.BaseURL(o.port), Token: o.token, HealthTimeout: serverHealthTimeout}
	// Asked before anything stops: once it has stopped, a server says nothing,
	// and once the old one has, a program that keeps the new one from the port
	// leaves none running.
	configured := client.AskPort(ctx)
	old := configured.Server
	target, found, err := serverToStop(ctx, out, o, client, configured)
	if err != nil {
		return false, err
	}
	if found {
		if stoppedOld, err = stopToHandOver(ctx, out, o, target); err != nil {
			return false, err
		}
	}
	if !stoppedOld {
		if ctx.Err() == nil {
			return false, nil
		}
		port := o.port
		if found {
			port = target.port
		}
		return false, interruptedError(o, port)
	}
	if o.elevated {
		out.Printf("Stopped the old server; run loadline open from a normal shell to start the new one.\n")
		return true, nil
	}
	// A session's hook or status line may have started the next server the
	// moment the port was free, and one started now would find it taken.
	next, answers := client.ServerInfo(ctx)
	if !answers {
		start := serverctl.StartOptions{Exe: o.exe, Spawn: o.spawn, After: o.after, Wait: handoverStartWait}
		if next, err = startServer(ctx, client, o.port, start); err != nil {
			return true, fmt.Errorf("the old server stopped, but the new one did not start: %w; %s", err, startAdvice(ctx, client, o))
		}
	}
	// Whatever took the port first answers, also in place of a server install
	// has started, and a demo answers as a server does.
	switch {
	case next.Demo:
		return true, fmt.Errorf("the old server stopped, but a demo now has port %d, so no server can start there; "+
			"run loadline stop, and a running session starts the server", o.port)
	case next.Version != Version:
		out.Printf("Stopped the old server, but the server that now answers on port %d runs %s, not %s; "+
			"run loadline stop, and a running session starts the new one; then reload an open dashboard.\n", o.port, forward.ShownVersion(next.Version), Version)
		return true, nil
	}
	switch {
	case target.port != o.port:
		out.Printf("Moved the Loadline server from port %d to port %d; run loadline open to see its dashboard.\n", target.port, o.port)
	case old.Demo:
		out.Printf("Stopped the demo on port %d and started the Loadline server on %s; run loadline open to see its dashboard.\n", o.port, Version)
	// A page never reloads itself. One left open from 0.2.0 or later says when
	// it needs to be reloaded, but one from before that does not.
	case o.replaced:
		out.Printf("Restarted the Loadline server on %s; reload an open dashboard.\n", Version)
	default:
		out.Printf("Restarted the Loadline server on %s, in place of %s from an earlier install; reload an open dashboard.\n",
			Version, forward.ShownVersion(old.Version))
	}
	return true, nil
}

// interruptedError says that install was interrupted before it could ask the
// server on port to stop, and what to run instead. What keeps a new server
// from starting (cannotStart) comes first, since loadline open would start
// none either.
func interruptedError(o handoverOptions, port int) error {
	const inPlace = "the binary and the settings are in place, but install was interrupted before it could hand the server over"
	advice := fmt.Sprintf("if one runs on port %d, %s", port, stopThenOpen(port, o.elevated))
	if o.cannotStart != nil {
		return fmt.Errorf("%s, and a new one could not start: %w; once that is put right, %s", inPlace, o.cannotStart, advice)
	}
	return fmt.Errorf("%s; %s", inPlace, advice)
}

// stopThenOpen says how the user replaces the server on port, when install
// runs elevated or not.
func stopThenOpen(port int, elevated bool) string {
	advice := fmt.Sprintf("run loadline stop --port %d and then loadline open", port)
	if elevated {
		advice += " from a normal shell"
	}
	return advice
}

// stopTarget is the server that a hand-over asks to stop.
type stopTarget struct {
	port int
	// holderPID is its process when it holds the history, as the lock's
	// record names it, and 0 when it does not.
	holderPID int
}

// serverToStop returns the server that a hand-over asks to stop, or false
// when it asks none. configured is what answers on the configured
// port. It asks the first of these:
//
//   - The server that holds the history, when it was started on its
//     configured port and that is no longer the configured one, as after the
//     port changed in the config: no server can start beside it.
//   - Whatever server is on the configured port, once install has replaced
//     the binary. That may be a demo: the hooks' server needs the port.
//   - The server on the configured port, when it names another version than
//     the installed binary's: an earlier install left it running.
//
// It asks none, and says why, when no server could start in its place. That
// is so while a server that the user started with serve --port holds the
// history. They chose its port, often because the configured one cannot take
// a server, and install cannot tell whether it now can. It is so too while a
// demo, another Loadline server or another program answers on the port that
// the history's holder would move to; another program is an error, as only
// the user can make way then. What has that port but says nothing, and does
// not hang up, may be a server that a hook started, which waits for the
// history, so the holder is moved all the same. A port that nothing answers
// on is tried first: one that the system reserves, or that a program has
// without listening, takes no server either.
//
// A demo of 0.1.1 or earlier gives the same health answer as a server, but
// holds no history, while every server since 0.1.1 holds it and records its
// port. So a server that names another version is asked only when the
// history's holder is recorded on its port. Any other is left alone, and the
// user told: it may be such a demo or another installation's, though also a
// server from 0.1.0, or one whose file system takes no lock. So is one whose
// version is none that Loadline could have.
func serverToStop(ctx context.Context, out *console.Printer, o handoverOptions, client forward.Client, configured forward.PortAnswer) (target stopTarget, found bool, err error) {
	holder, recorded := historyAt(o.lockPath).Holder() //nolint:contextcheck // it asks for the lock without waiting
	elsewhere := recorded && holder.Port != o.port
	server := configured.Server
	onPort := stopTarget{port: o.port}
	if recorded && !elsewhere {
		onPort.holderPID = holder.PID
	}
	switch {
	case elsewhere && holder.PortGiven:
		out.Printf("Note: the Loadline server on port %d was started with serve --port, and was left running; "+
			"while it runs, no server starts on the configured port %d. Stop it with loadline stop --port %d to let one start there.\n",
			holder.Port, o.port, holder.Port)
		return stopTarget{}, false, nil
	case elsewhere && configured.IsLoadline:
		taker := "another Loadline server, or an earlier version's demo,"
		if server.Demo {
			taker = "a demo"
		}
		out.Printf("Note: %s has the configured port %d, so no server can start there, and the Loadline server on port %d was left running. "+
			"To move it, run loadline stop --port %d, or, if stop says that it belongs to another installation, set another port in the config, "+
			"then run loadline install again.\n", taker, o.port, holder.Port, o.port)
		return stopTarget{}, false, nil
	case elsewhere && configured.IsOther:
		return stopTarget{}, false, fmt.Errorf("another program has the configured port %d, so no server can start there, and the Loadline server on port %d was left running; "+
			"to move it, stop that program or set another port in the config, then run loadline install again", o.port, holder.Port)
	case elsewhere:
		if configured.NothingMet() && ctx.Err() == nil {
			if refusal := tryPort(ctx, o.port); refusal != nil {
				// A server that a hook has started since may have the port.
				configured = client.AskPort(ctx)
				if configured.NothingMet() {
					return stopTarget{}, false, noServerThereError(o.port, holder.Port, refusal)
				}
				return serverToStop(ctx, out, o, client, configured)
			}
		}
		return stopTarget{port: holder.Port, holderPID: holder.PID}, true, nil
	case o.replaced:
		return onPort, true, nil
	case !configured.IsLoadline || server.Demo || server.Version == Version:
		return stopTarget{}, false, nil
	case !recorded || !forward.VersionForm(server.Version):
		out.Printf("Note: the Loadline server on port %d runs %s, not %s, and was left running: it may be a demo, or belong to another installation. "+
			"To replace it, run loadline stop, which stops it or says how to end it, and a running session starts the new one; "+
			"if stop says that it belongs to another installation, set another port in the config, then run loadline install again.\n",
			o.port, forward.ShownVersion(server.Version), Version)
		return stopTarget{}, false, nil
	}
	return onPort, true, nil
}

// stopToHandOver asks target to stop, with the installation's token, and
// reports whether it stopped. What the user can do about one that cannot be
// asked, or does not take the token, it prints; what failed, it returns,
// saying what to run.
func stopToHandOver(ctx context.Context, out *console.Printer, o handoverOptions, target stopTarget) (bool, error) {
	port := target.port
	client := forward.Client{BaseURL: wire.BaseURL(port), Token: o.token, HealthTimeout: serverHealthTimeout}
	if o.cannotStart != nil {
		if !client.Healthy(ctx) {
			return false, silentTargetError(ctx, o, target)
		}
		if serverctl.AskToken(ctx, client) == serverctl.TokenRefused {
			noteNotOurs(out, target)
			return false, nil
		}
		return false, fmt.Errorf("the server on port %d was left running, since a new one could not start: %w; "+
			"once that is put right, run loadline stop --port %d and then loadline open", port, o.cannotStart, port)
	}
	outcome := stopServer(ctx, client, o.after)
	switch outcome.Kind {
	case serverctl.NoServer:
		return false, silentTargetError(ctx, o, target)
	case serverctl.CannotAsk:
		out.Printf("%s", oldServerInstruction(runtime.GOOS, port))
		return false, nil
	case serverctl.NotOurs:
		noteNotOurs(out, target)
		return false, nil
	case serverctl.StillRunning:
		return false, fmt.Errorf("%w; once it has stopped, run loadline open", stillRunningError(port, outcome))
	case serverctl.Failed:
		return false, fmt.Errorf("stop the server on port %d: %w; run loadline open", port, outcome.Err)
	default:
		return true, nil
	}
}

// noteNotOurs says that target did not take the installation's token, and how
// to go on. While it holds the history, as this installation's own does when
// the token file was replaced, no server starts on another port either.
func noteNotOurs(out *console.Printer, target stopTarget) {
	out.Printf("Note: %v.\n", leftRunningError(target.port))
	if target.holderPID != 0 {
		out.Printf("It holds the data directory, so no other server starts while it runs. If it is yours, end its process, %d, then run loadline install again; "+
			"a running session then starts the installed server.\n", target.holderPID)
		return
	}
	out.Printf("If it is yours, end its process, or else set another port in the config; then run loadline install again, " +
		"and a running session starts the installed server.\n")
}

// silentTargetError says what is wrong when target does not answer: nothing,
// unless it still holds the history, and so keeps every other server from
// starting (silentHolderError). When ctx has ended, silence tells nothing: that
// cuts the question short.
func silentTargetError(ctx context.Context, o handoverOptions, target stopTarget) error {
	holder, held := historyAt(o.lockPath).Holder() //nolint:contextcheck // it asks for the lock without waiting
	if ctx.Err() == nil && held && holder.PID == target.holderPID {
		return silentHolderError(holder)
	}
	return nil
}

// removeAsideSettlingAndSay is removeAsideAndSay after a hand-over: while
// one of the binaries earlier upgrades moved aside in dataDir is still there,
// held as the server that ran it lets go of it, it tries again, until
// asideSettleBudget is spent.
func removeAsideSettlingAndSay(out *console.Printer, stdio console.IO, dataDir string) {
	deadline := time.Now().Add(asideSettleBudget)
	delay := time.Millisecond
	var removed []string
	for {
		gone, err := removeAside(dataDir)
		removed = append(removed, gone...)
		if err != nil || !time.Now().Add(delay).Before(deadline) || !asideLeft(dataDir) {
			sayAsideRemoved(out, dataDir, removed)
			warnAside(stdio, err)
			return
		}
		time.Sleep(delay)
		delay = min(2*delay, maxAsideSettleDelay)
	}
}

// asideLeft reports whether a binary an earlier upgrade moved aside is still
// in dataDir. One that cannot be looked for is not waited for: removing it
// failed alike, and said so.
func asideLeft(dataDir string) bool {
	left, err := asideBinaries(dataDir)
	return err == nil && len(left) > 0
}

// silentHolderError says that holder, which holds the history's lock, does
// not answer, and what to do about it. One that starts or stops is silent for
// a moment too, and one that stops may still be writing the history.
func silentHolderError(holder serverlock.Holder) error {
	return fmt.Errorf("the Loadline server on port %d holds the data directory but does not answer, so no other server can start. "+
		"It may be starting or stopping: run loadline install again in a moment. "+
		"If it still does not answer then, end its process, %d, and run loadline install again", holder.Port, holder.PID)
}

// startAdvice says what to do once the new server has not started. While
// another program has the port, loadline open would fail the same way. A
// server that is slow to start has the port as well, and may say as little,
// but it holds the history's lock or waits for it. So whatever has the port is
// another program only when the lock is free, and that is asked last, when a
// server has had the time to take it. Where the lock cannot be taken, as on a
// file system without locks, nothing tells the two apart.
func startAdvice(ctx context.Context, client forward.Client, o handoverOptions) string {
	taker := client.AskPort(ctx)
	if !taker.IsOther && !taker.IsSilent {
		return "run loadline open"
	}
	lock, err := acquireLock(ctx, o.lockPath, 0, nil)
	if err != nil {
		return "run loadline open"
	}
	_ = lock.Release()
	return fmt.Sprintf("another program has the configured port %d: stop that program or set another port in the config, then run loadline install again", o.port)
}

// tryPort reports why no server could listen on port, or nil when one could.
// It listens there for a moment itself, on the loopback address alone, as a
// server does. A hook that asks the port in that moment gets no answer, as it
// would have a moment earlier, and starts a server. One that starts just then
// finds the port taken and leaves quietly (listenRefusal), as the history is
// still held.
func tryPort(ctx context.Context, port int) error {
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", wire.ListenAddress(port))
	if err != nil {
		return err
	}
	return listener.Close()
}

// noServerThereError says that the configured port takes no server, though
// nothing answers there, for the reason err gives, and that the server on
// holderPort was left running for it.
func noServerThereError(port, holderPort int, err error) error {
	why := fmt.Sprintf("the configured port %d cannot be used (%v)", port, err)
	switch {
	case isAccessDenied(err):
		why = fmt.Sprintf("the configured port %d %s", port, accessDeniedReason)
	case isAddrInUse(err):
		why = fmt.Sprintf("another program has the configured port %d", port)
	}
	return fmt.Errorf("%s, so no server can start there, and the Loadline server on port %d was left running; "+
		"to move it, set another port in the config, then run loadline install again", why, holderPort)
}
