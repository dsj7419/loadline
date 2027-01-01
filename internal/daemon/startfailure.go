package daemon

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/datadir"
)

// startFailureMessage is the message of the log record that says why a
// server could not start.
const startFailureMessage = "loadline could not start"

// logStartFailure appends one record of cause, why the server could not start,
// to the log in dataDir, as far as it can. A server that a hook or a status
// line started has a stderr that goes nowhere, so the log is where to find out
// why no server answers.
func logStartFailure(dataDir, trustFrom string, cause error) {
	if !usersAlone(dataDir, trustFrom) {
		return
	}
	appendToLog(dataDir, func(log *slog.Logger) { log.Error(startFailureMessage, "err", cause) })
}

// usersAlone reports whether the log may be written into dataDir, which nothing has
// secured, as datadir.Check finds it: one that is not there yet is left to a start
// that gets far enough to secure it, and one that Loadline refuses may hold a link,
// or someone else's file, where the log would go.
func usersAlone(dataDir, trustFrom string) bool {
	problem, err := datadir.Check(dataDir, trustFrom)
	return err == nil && problem == ""
}

// appendToLog has write put one record into the log in dataDir, as far as it
// can, for a server that does not hold the log: another one may be running. It
// opens the log for this record alone, in append mode, creating it private,
// without the rotation of the running server's log; the record goes in one
// write, so it lands whole beside what a running server writes.
func appendToLog(dataDir string, write func(log *slog.Logger)) {
	file, err := os.OpenFile(filepath.Clean(filepath.Join(dataDir, logName)), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = file.Close() }()
	write(slog.New(slog.NewTextHandler(file, nil)))
}
