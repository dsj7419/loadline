package cli

import (
	"errors"

	"github.com/dsj7419/loadline/internal/serverlock"
)

// recordedHolder returns the server that recorded itself in the lock's file
// at lockPath, while the process it recorded runs. It is for the commands
// that only look: it reads the file, and neither takes the lock, as
// historyHeld does to learn whether it is held, nor creates anything.
//
// What it returns is good enough to name a server, and for no more. A server
// that crashed or was ended leaves its record behind, and the system may
// since have given its process ID to another program: the server named is
// then gone. The loadline stop --port that is said to stop it finds none on
// its port and says so, and that the process may not be a loadline. The
// loadline install that the doctor says will move it finds none to move, and
// clears the record as it tries the lock, so the next doctor names nobody.
// So does one that the doctor says will hand over the server on the
// configured port, when what answers there is an old demo: install leaves
// that running, and says so. Nothing is ever stopped on the word of the
// record: stop and install ask the server that answers on a port, and wait
// for the process that its answer names.
func recordedHolder(lockPath string) (serverlock.Holder, bool) {
	holder, known := serverlock.ReadHolder(lockPath)
	if !known || !processRuns(holder.PID) {
		return serverlock.Holder{}, false
	}
	return holder, true
}

// processRuns reports whether the process pid runs. One that the system will
// not let be watched does, as awaitStop takes it to.
func processRuns(pid int) bool {
	process, err := watchProcess(pid)
	if err != nil {
		return errors.Is(err, errCannotWatch)
	}
	defer process.close()
	exited, err := process.exited()
	return err == nil && !exited
}
