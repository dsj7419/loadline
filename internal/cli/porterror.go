package cli

import (
	"fmt"
	"time"
)

func askInterruptedError(port int, err error) error {
	return fmt.Errorf("ask the server on port %d: %w", port, err)
}

func takenPortError(port int) error {
	return fmt.Errorf("port %d is in use by another program", port)
}

// demoNote tells the user that a demo has port, what comes of it, and how to
// end it.
func demoNote(port int, effect string) string {
	return fmt.Sprintf("Note: a demo has port %d, so %s; run loadline stop to end it.\n", port, effect)
}

func silentPortError(port int, waited time.Duration) error {
	return fmt.Errorf("port %d is in use, but what has it did not answer within %v: it may be a Loadline server that is busy, "+
		"or another program; try again in a moment, or run loadline doctor", port, waited)
}

// unclearPortError says that no connection to port came about within waited,
// which a computer that stalls can cause whether a server runs or not.
func unclearPortError(port int, waited time.Duration) error {
	return fmt.Errorf("cannot tell whether a Loadline server runs on port %d: no connection to it came about within %v; "+
		"try again in a moment, or run loadline doctor", port, waited)
}
