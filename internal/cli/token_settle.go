package cli

import (
	"context"
	"fmt"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/install"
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
// said, or another installation's.
func (r rotation) settle(ctx context.Context, stopped bool, oldTok, newTok []byte) error {
	newClient := forward.Client{BaseURL: wire.BaseURL(r.port), Token: newTok, HealthTimeout: serverHealthTimeout}
	oldClient := forward.Client{BaseURL: wire.BaseURL(r.port), Token: oldTok, HealthTimeout: serverHealthTimeout}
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
			r.restart(ctx, newClient)
			stopped = false
		case portOther:
			return notOursError(r.port)
		case portUnclear:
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
func (r rotation) look(ctx context.Context, newClient, oldClient forward.Client) portState {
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
// the old when it refuses the new: the new token taken is the goal, the old
// taken that it is still on the old token, both refused another installation's,
// and no clear answer unclear.
func (r rotation) classifyToken(ctx context.Context, newClient, oldClient forward.Client) portState {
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

// restart puts the installed server back after settle emptied the port, or, in
// an elevated shell, says it was not started, since a server it started would
// keep those rights. A failed start is not fatal: the token has changed and
// loadline open can start one, so it says so and settle looks again.
func (r rotation) restart(ctx context.Context, client forward.Client) {
	if isElevated() {
		r.out.printf("This shell is elevated, so the server was not started again; run loadline open from a normal shell.\n")
		return
	}
	if err := r.startInstalled(ctx, client); err != nil {
		r.out.printf("The server did not start again: %v; run loadline open.\n", err)
	}
}

// restartStopped starts the server again after rotate stopped one but could not
// change the token, so stopping leaves the port no barer than it found it. The
// token is unchanged, so a server that answers is rightly on the old one;
// settle, not this, guards the token after a swap. Elevated, or where a session
// already started one, it starts none.
func (r rotation) restartStopped(ctx context.Context) {
	if isElevated() {
		r.out.printf("This shell is elevated, so the server was not started again; run loadline open from a normal shell.\n")
		return
	}
	client := forward.Client{BaseURL: wire.BaseURL(r.port), HealthTimeout: serverHealthTimeout}
	if _, answers := client.ServerInfo(ctx); answers {
		return
	}
	if err := r.startInstalled(ctx, client); err != nil {
		r.out.printf("The server did not start again: %v; run loadline open.\n", err)
	}
}

// startInstalled starts the installed server on the configured port and waits
// for it to answer. handoverStartWait, not the shorter start wait: the server
// it starts may first wait out the lock a meanwhile-started session holds until
// it reads the new token.
func (r rotation) startInstalled(ctx context.Context, client forward.Client) error {
	exe := filepath.FromSlash(install.InstalledPath(r.paths.DataDir))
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

// notCertainError builds the message from opening: how to make the port safe by
// hand, naming the process when the history's record does. It never advises
// loadline stop, which sends the new token a server on the old one refuses, so
// only ending the process and starting again replaces it.
func (r rotation) notCertainError(opening string) error {
	const tail = "then run loadline open to start the server on the new token"
	if holder, runs := historyAt(r.paths.ServerLock).Recorded(); runs && holder.Port == r.port {
		return fmt.Errorf("%s; end its process, %d, %s", opening, holder.PID, tail)
	}
	return fmt.Errorf("%s; end that process, %s", opening, tail)
}
