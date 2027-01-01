package doctor

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/serverlock"
)

// otherPortHint is the way out when what has the configured port cannot make
// way for the server.
const otherPortHint = "set another port in the config, then run loadline install again"

// configFirst is the advice where what else to do depends on a config that does
// not load: install refuses it.
const configFirst = "fix the config first, then run loadline doctor again"

// serverCheck is the server check when a server that says running of itself
// answers at url, and did with the installation's token what took says. A
// demo there shows no session, and keeps the port from the server. A server
// of another version than this loadline's runs on from another install's
// binary, and the check says whether install hands it over (installAdvice).
// While the data directory fails its check, the record there is not read, and
// what install will do cannot be told.
func serverCheck(d Deps, url string, running serverclient.Info, dataDir Check, took serverctl.TokenAnswer) Check {
	const name = "server"
	if !running.Demo && running.Version == d.Version {
		return Check{Name: name, Status: OK, Detail: "running at " + url}
	}
	found := fmt.Sprintf("running at %s, on %s, not this loadline's %s: ", url, serverclient.ShownVersion(running.Version), d.Version)
	if running.Demo {
		found = "a demo answers at " + url + ", so no server can start there: "
	}
	holder := recordedHolder(d, dataDir)
	var advice string
	switch {
	case d.ConfigBroken:
		advice = configFirst
	case took == serverctl.TokenRefused:
		advice = "loadline install and loadline stop leave it running, as it holds a different token than this installation's: " +
			"end its process if it is yours, " + afterRefusal(holder, d.Port)
	case running.Demo:
		advice = afterStop("run loadline stop", holder, d.Port, "the server")
	case dataDir.Status != OK:
		advice = "fix the data directory first, then run loadline doctor again"
	default:
		advice = installAdvice(d, running, holder, took)
	}
	return Check{Name: name, Status: Warn, Detail: found + advice}
}

// afterRefusal says what else to do about a server on port that refuses the
// token, while holder, if known, holds the data directory. When that is the
// server itself, no other starts on another port either while it runs. The
// check does not name its process, as install does: a record that outlived
// its server may name another program's.
func afterRefusal(holder *serverlock.Holder, port int) string {
	if holder != nil && holder.Port == port {
		return "then run loadline install again"
	}
	return "or " + otherPortHint + endServePort(holder, port)
}

// endServePort goes on to say what ends holder when it was started with serve
// --port on another port than port, and is "" when it was not: no other server
// starts while it runs, on whatever port, and install leaves it running.
func endServePort(holder *serverlock.Holder, port int) string {
	if (serverctl.Handover{Port: port, Holder: holder}).Decide() != serverctl.PortChosen {
		return ""
	}
	return "; " + makeWay(holder, port)
}

// installAdvice says what install does with the server on the configured port
// that says running of itself, while holder, if known, holds the data
// directory. It is for a server of another version than d.Version that is no
// demo: serverCheck answers for the others. The holder can be asked to stop,
// as every server that records itself can, so with the token taken it is
// handed over. Of the others that is not certain: a server of 0.1.0 cannot be
// asked.
func installAdvice(d Deps, running serverclient.Info, holder *serverlock.Holder, took serverctl.TokenAnswer) string {
	// Where the two binaries cannot be compared, install fails and replaces none.
	replaces, _ := d.ReplacesBinary()
	handover := serverctl.Handover{
		Port: d.Port, Version: d.Version, Replaced: replaces,
		Answer: serverclient.PortAnswer{IsLoadline: true, Server: running}, Holder: holder,
	}
	switch decision := handover.Decide(); decision {
	case serverctl.StopHolder, serverctl.StopAny:
		if decision == serverctl.StopHolder && took == serverctl.TokenTaken {
			return "run loadline install to hand the server over"
		}
		return "run loadline install, which hands the server over or says what to do instead"
	case serverctl.PortChosen, serverctl.PortServed, serverctl.NotKnownOurs:
	case serverctl.NothingToStop, serverctl.MoveHolder, serverctl.PortForeign:
		// None of these comes of such a server on the configured port.
	}
	return "loadline install leaves it running, as it may be a demo, or belong to another installation; to replace it, " +
		afterStop("run loadline stop, which stops it or says how to end it", holder, d.Port, "the new one") +
		"; if stop says that it belongs to another installation, " + otherPortHint
}

// afterStop says, after stop, which says to stop what has port, what then
// starts there: a session starts next, unless a server elsewhere holds the
// data directory.
func afterStop(stop string, holder *serverlock.Holder, port int, next string) string {
	if way := makeWay(holder, port); way != "" {
		return stop + "; " + way
	}
	return stop + ", and the next Claude Code session starts " + next
}

// recordedHolder returns the server that holds the data directory, or nil
// when none is known to.
func recordedHolder(d Deps, dataDir Check) *serverlock.Holder {
	if dataDir.Status != OK {
		return nil
	}
	holder, runs := d.Holder()
	if !runs {
		return nil
	}
	return &holder
}

// heldElsewhere says that holder holds the data directory from another port
// than port, which keeps any other server from starting, and how it got that
// port, or is "" when that is not so.
func heldElsewhere(holder *serverlock.Holder, port int) string {
	if holder == nil || holder.Port == port {
		return ""
	}
	origin := "from before the port changed"
	if holder.PortGiven {
		origin = "started with serve --port"
	}
	return fmt.Sprintf("the server on port %d, %s, holds the data directory", holder.Port, origin)
}

// makeWay says what makes way for a server on port while holder serves
// another, and is "" when it does not. It goes by what install does once
// nothing else has port, though install moves no server that refuses the token.
func makeWay(holder *serverlock.Holder, port int) string {
	held := heldElsewhere(holder, port)
	switch (serverctl.Handover{Port: port, Holder: holder}).Decide() {
	case serverctl.PortChosen:
		return held + fmt.Sprintf(", so none starts on port %d while it runs: run loadline stop --port %d", port, holder.Port)
	case serverctl.MoveHolder:
		return held + fmt.Sprintf(": run loadline install, which moves it to port %d or says what to do instead", port)
	case serverctl.NothingToStop, serverctl.StopHolder, serverctl.StopAny, serverctl.PortServed, serverctl.PortForeign, serverctl.NotKnownOurs:
	}
	return ""
}

// startAdvice says what starts a server where nothing keeps one from starting.
// loadline serve may refuse while the installed program is not known to be this
// one. A session starts that program in any case.
func startAdvice(d Deps) string {
	const session = "the next Claude Code session starts it"
	replaces, err := d.ReplacesBinary()
	if _, statErr := os.Stat(filepath.FromSlash(d.Exe)); !errors.Is(statErr, fs.ErrNotExist) && (replaces || err != nil) {
		return session
	}
	return session + ", or run loadline serve"
}

// noServerCheck is the server check when nothing answers as Loadline at url,
// on d.Port, while holder, if known, holds the data directory. otherProgram
// says that something else answers there: no session then starts a server on
// that port, and install moves none to it.
func noServerCheck(d Deps, url string, otherProgram bool, holder *serverlock.Holder) Check {
	why := cmp.Or(makeWay(holder, d.Port), startAdvice(d))
	switch {
	case otherProgram && d.PortGuessed:
		why = fmt.Sprintf("another program has the default port %d, and the config, which cannot be read, may name another: "+configFirst, d.Port)
	case d.ConfigBroken:
		why = "no server starts until the config is put right" + endServePort(holder, d.Port)
		if otherProgram {
			why = fmt.Sprintf("another program has the configured port %d, and ", d.Port) + why
		}
	case otherProgram:
		why = fmt.Sprintf("another program has the configured port %d, so no server can start there", d.Port)
		handover := serverctl.Handover{Port: d.Port, Answer: serverclient.PortAnswer{IsOther: true}, Holder: holder}
		if handover.Decide() == serverctl.PortForeign {
			why += ", and " + heldElsewhere(holder, d.Port)
		}
		why += ": stop that program or " + otherPortHint + endServePort(holder, d.Port)
	}
	return Check{Name: "server", Status: Fail, Detail: "no Loadline server answers at " + url + "; " + why}
}
