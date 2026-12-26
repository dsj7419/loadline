package cli

import (
	"github.com/dsj7419/loadline/internal/datadir"
)

// trustFrom is "" in Loadline itself, so that the check that nobody else can
// move the data directory aside goes up to the volume root. Tests set it to
// the temporary folder they work in.
var trustFrom string

// secureDataDir secures the data directory, making and reporting it where
// needed. It is for callers that secure the directory whether or not it is
// there yet, such as install once it is about to create it; a caller that must
// leave a missing directory alone uses datadir.SecureIfPresent.
func secureDataDir(dir string) (droppedSpoolEvents int, err error) {
	return datadir.SecureAndReport(dir, trustFrom)
}

// noteDroppedSpoolEvents prints the sentence datadir gives for the events a
// remade spool dropped, and nothing when none were.
func noteDroppedSpoolEvents(out *printer, dropped int) {
	if note := datadir.DroppedSpoolNote(dropped); note != "" {
		out.printf("%s\n", note)
	}
}
