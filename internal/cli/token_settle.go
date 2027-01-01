package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/wire"
)

// portState is what look found on the port after the token changed.
type portState int

const (
	// portEmpty: nothing of Loadline's — a refused connection, or another
	// program.
	portEmpty portState = iota
	// portNewToken: a Loadline server that took the new token.
	portNewToken
	// portOldToken: a Loadline server that took the old token and refuses the
	// new.
	portOldToken
	// portOther: a Loadline server that refuses both tokens, so belongs to
	// another installation.
	portOther
	// portUnclear: a Loadline server that gave no clear answer, or something
	// that holds the port in silence.
	portUnclear
)

// settle makes certain the port serves the new token, or holds nothing of
// Loadline's, before rotate says every sign-in has ended. It returns nil when
// certain, else the error to print: a server on the old token, one that never
// said, another installation's, or an interruption before it was certain.
func (r rotation) settle(ctx context.Context, stopped bool, oldTok, newTok []byte) error {
	newClient := serverclient.Client{BaseURL: wire.BaseURL(r.port), Token: newTok, HealthTimeout: serverHealthTimeout}
	oldClient := serverclient.Client{BaseURL: wire.BaseURL(r.port), Token: oldTok, HealthTimeout: serverHealthTimeout}
	for stops := 0; ; {
		switch r.look(ctx, newClient, oldClient) {
		case portNewToken:
			return nil
		case portEmpty:
			// Nothing holds the port. A server rotate stopped is put back; where
			// it stopped none, none is started, as before.
			if !stopped {
				return nil
			}
			r.restartStopped(ctx)
			stopped = false
		case portOther:
			return leftRunningError(r.port)
		case portUnclear:
			// An ended ctx cuts every question short, so a silent port tells nothing.
			if ctx.Err() != nil {
				return r.interruptedError(stopped)
			}
			return r.unclearError()
		case portOldToken:
			if stops >= maxRotateStops {
				return r.oldTokenError()
			}
			stops++
			// Best effort: look again whatever comes of it. A stop that finds
			// nothing, or that cannot watch the process, is not the old token
			// still answering; the next look tells the truth, and the count
			// bounds a server a session keeps starting.
			stopServer(ctx, oldClient, nil)
			stopped = true
		}
	}
}

// look probes the port and says what holds it. It waits out a server that is
// starting or waiting for the lock, which takes the port but says nothing until
// it serves, as startServer's own wait does; a port that stays silent is
// unclear, not empty.
func (r rotation) look(ctx context.Context, newClient, oldClient serverclient.Client) portState {
	answer := newClient.AskPort(ctx)
	switch {
	case answer.IsLoadline:
		return r.classifyToken(ctx, newClient, oldClient)
	case answer.IsSilent, answer.IsUnclear:
		if _, answers, _ := serverctl.AwaitAnswer(ctx, newClient, nil, handoverStartWait); answers {
			return r.classifyToken(ctx, newClient, oldClient)
		}
		return portUnclear
	default: // a refused connection, or another program
		return portEmpty
	}
}

// classifyToken asks a Loadline server what it makes of the new token, and of
// the old when it refuses the new.
func (r rotation) classifyToken(ctx context.Context, newClient, oldClient serverclient.Client) portState {
	switch serverctl.AskToken(ctx, newClient) {
	case serverctl.TokenTaken:
		return portNewToken
	case serverctl.TokenRefused:
		switch serverctl.AskToken(ctx, oldClient) {
		case serverctl.TokenTaken:
			return portOldToken
		case serverctl.TokenRefused:
			return portOther
		default:
			return portUnclear
		}
	default: // TokenUnknown
		return portUnclear
	}
}

// restart puts the installed server back, or, in an elevated shell, says it was
// not started, since a server it started would keep those rights. A failed start
// is not fatal: loadline open can start one, so it says so.
func (r rotation) restart(ctx context.Context, client serverclient.Client) {
	if isElevated() {
		r.out.Printf("This shell is elevated, so the server was not started again; run loadline open from a normal shell.\n")
		return
	}
	if err := r.startInstalled(ctx, client); err != nil {
		r.out.Printf("The server did not start again: %v; run loadline open.\n", err)
	}
}

// restartStopped puts a server back after rotate stopped one, whether or not the
// token has changed, so stopping leaves the port no barer than it found it. A
// server already answers when a session started one meanwhile; otherwise
// restart starts the installed one, or notes why it could not.
func (r rotation) restartStopped(ctx context.Context) {
	client := serverclient.Client{BaseURL: wire.BaseURL(r.port), HealthTimeout: serverHealthTimeout}
	if _, answers := client.ServerInfo(ctx); answers {
		return
	}
	r.restart(ctx, client)
}

// startInstalled starts the installed server on the configured port and waits
// for it to answer. handoverStartWait, not the shorter start wait: the server
// it starts may first wait out the lock a meanwhile-started session holds until
// it reads the new token.
func (r rotation) startInstalled(ctx context.Context, client serverclient.Client) error {
	exe := filepath.FromSlash(selfinstall.Path(r.paths.DataDir))
	start := serverctl.StartOptions{Exe: exe, Spawn: spawnServer, Wait: handoverStartWait}
	_, err := startServer(ctx, client, r.port, start)
	return err
}

// oldTokenError says a server on the port still answers the old token and
// refuses the new one, so a dashboard signed in with the old token still opens.
func (r rotation) oldTokenError() error {
	return r.notCertainError(fmt.Sprintf("the server on port %d still answers the old token and refuses the new one, "+
		"so a dashboard signed in with the old token still works", r.port))
}

// unclearError says a server on the port never said which token it takes, so a
// dashboard signed in with the old one may still work.
func (r rotation) unclearError() error {
	return r.notCertainError(fmt.Sprintf("the server on port %d did not say which token it takes, "+
		"so a dashboard signed in with the old one may still work", r.port))
}

// interruptedError says that rotate was interrupted before it was certain of the
// port, where a server may run or not. Where it had stopped one and started none
// since, it says that instead: nothing else tells the user.
func (r rotation) interruptedError(stopped bool) error {
	cut := fmt.Sprintf("token rotate was interrupted before it was certain of port %d", r.port)
	if stopped {
		cut = fmt.Sprintf("token rotate stopped the server on port %d and was interrupted before it started one again", r.port)
	}
	return r.notCertainError(cut + ": if a server runs there now, a dashboard signed in with the old token may still work")
}

// notCertainError builds the message from opening: how to make the port safe by
// hand, naming the process when the history's record does. It never advises
// loadline stop, which sends the new token a server on the old one refuses, so
// only ending the process and starting again replaces it. In an elevated shell
// it asks for a normal one, as the server that open starts keeps its rights.
func (r rotation) notCertainError(opening string) error {
	tail := "then run loadline open"
	if isElevated() {
		tail += " from a normal shell"
	}
	tail += " to start the server on the new token"
	if holder, runs := historyAt(r.paths.ServerLock).Recorded(); runs && holder.Port == r.port {
		return fmt.Errorf("%s; end its process, %d, %s", opening, holder.PID, tail)
	}
	return fmt.Errorf("%s; end that process, %s", opening, tail)
}
