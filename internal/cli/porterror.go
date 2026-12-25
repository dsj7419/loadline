package cli

import (
	"fmt"
	"time"
)

// askInterruptedError says that the question to port was cut short by err.
func askInterruptedError(port int, err error) error {
	return fmt.Errorf("ask the server on port %d: %w", port, err)
}

// takenPortError says that another program has port.
func takenPortError(port int) error {
	return fmt.Errorf("port %d is in use by another program", port)
}

// silentPortError says that what has port has not answered within waited.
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
