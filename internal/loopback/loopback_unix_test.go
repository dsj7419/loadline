//go:build !windows

package loopback_test

import (
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/loopback"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// A port below 1024 is not open to an ordinary user, unless the system is set
// up to give it to everyone, as in many containers.
func TestListen_APortOfTheSystemIsDenied(t *testing.T) {
	const port = 1
	if os.Geteuid() == 0 {
		skiptest.OutsideCI(t, "root may take any port")
	}
	if loopback.Try(t.Context(), port) == nil {
		skiptest.OutsideCI(t, "this system gives port %d to every user", port)
	}

	assertRefused(t, port, false, true)
}
