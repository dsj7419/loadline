package serverctl

import (
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverlock"
)

// Handover is what tells which running server has to stop for the installed
// one to serve Port, the configured port.
type Handover struct {
	Port int
	// Version is the installed binary's.
	Version string
	// Replaced says that install puts that binary in place of another, which a
	// server already running still runs.
	Replaced bool
	// Answer is what has Port. Left empty, it asks what is decided once
	// nothing has it.
	Answer serverclient.PortAnswer
	// Holder is the server that holds the history, or nil when none is known
	// to. How it is known is the caller's to choose: History.Holder asks the
	// lock, and History.Recorded only reads.
	Holder *serverlock.Holder
}

// Decision is what a Handover comes to: the server to stop, or why none is.
type Decision int

const (
	// NothingToStop means that no server has to stop. Another program on Port,
	// or something there that says nothing, does not count as one. A demo there
	// is the user's own doing, and stays unless install replaces the binary.
	NothingToStop Decision = iota
	// MoveHolder stops the holder, which was started on its configured port,
	// when that is no longer the configured one: no server can start beside it.
	// What has Port but says nothing, and does not hang up, does not prevent
	// that: it may be a server that a hook started, which waits for the history.
	MoveHolder
	// StopHolder stops the holder, on Port: it names another version than the
	// installed binary's, so it runs one from an earlier install. Decide
	// prefers it to StopAny, as the holder can surely be asked to stop.
	StopHolder
	// StopAny stops whatever server is on Port, if one is, as install replaces
	// the binary. That may be a demo: the hooks' server needs the port.
	StopAny
	// PortChosen leaves the holder on the port that the user gave it with serve
	// --port, often because the configured one cannot take a server. Nothing
	// here tells whether it now can.
	PortChosen
	// PortServed leaves the holder where it is, as a demo or another Loadline
	// server has the port that it would move to.
	PortServed
	// PortForeign leaves the holder where it is, as another program has the
	// port that it would move to.
	PortForeign
	// NotKnownOurs leaves a server of another version on Port alone, as it is
	// not known to be the holder, or names a version that Loadline could not
	// have. A demo of 0.1.1 or earlier gives the same health answer as a server
	// but holds no history, while every server since 0.1.1 holds it and records
	// its port. So it may be such a demo or another installation's, though also
	// a server from 0.1.0, or one whose file system takes no lock.
	NotKnownOurs
)

// Decide tells which server has to stop. A holder on another port comes first,
// also when install replaces the binary: while it runs, no server can start on
// Port, whatever stops there.
func (h Handover) Decide() Decision {
	server := h.Answer.Server
	elsewhere := h.Holder != nil && h.Holder.Port != h.Port
	outdated := h.Answer.IsLoadline && !server.Demo && server.Version != h.Version
	switch {
	case elsewhere && h.Holder.PortGiven:
		return PortChosen
	case elsewhere && h.Answer.IsLoadline:
		return PortServed
	case elsewhere && h.Answer.IsOther:
		return PortForeign
	case elsewhere:
		return MoveHolder
	case outdated && h.Holder != nil && serverclient.VersionForm(server.Version):
		return StopHolder
	case h.Replaced:
		return StopAny
	case outdated:
		return NotKnownOurs
	}
	return NothingToStop
}
