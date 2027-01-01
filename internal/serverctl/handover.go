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
	// Holder is the server that holds the history, as History.Holder or
	// History.Recorded gives it, or nil when none is known to.
	Holder *serverlock.Holder
}

// Decision is what a Handover comes to: the server to stop, or why none is.
type Decision int

const (
	// NothingToStop means that no server has to stop. A demo on Port is the
	// user's own doing, and stays unless install replaces the binary.
	NothingToStop Decision = iota
	// MoveHolder stops the holder, which was started on its configured port,
	// when that is no longer the configured one: no server can start beside it.
	// Something silent on Port does not prevent that: it may be a server that a
	// hook started, which waits for the history.
	MoveHolder
	// StopHolder stops the holder, on Port, as it names another version than
	// the installed binary's. Every server that holds the lock can be asked to
	// stop, which is not certain of the one that StopAny stops.
	StopHolder
	// StopAny stops whatever server is on Port, if one is, as install replaces
	// the binary. That may be a demo: the hooks' server needs the port.
	StopAny
	// PortChosen leaves the holder on the port that the user gave it with serve
	// --port: the configured one may not be able to take a server, which
	// nothing here tells.
	PortChosen
	// PortServed leaves the holder where it is, as a demo or another Loadline
	// server has the port that it would move to.
	PortServed
	// PortForeign leaves the holder where it is, as another program has the
	// port that it would move to.
	PortForeign
	// NotKnownOurs leaves a server of another version on Port alone, as it is
	// not known to be the holder, or names a version that Loadline could not
	// have. It may be another installation's, or a demo of 0.1.1 or earlier,
	// whose health answer does not say that it is one. But it may also be a
	// server of 0.1.0, which took no lock, or one whose file system takes none.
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
