//go:build !windows

package porttest

import (
	"net"
	"testing"
)

// Not on Windows, whose firewall can ask the user about a program that listens
// on every address.
func TestPool_PassesOverAPortInUseOnEveryAddress(t *testing.T) {
	p := newPool(t)
	taken := takeFrom(t, p)
	listenOn(t, net.IPv4zero, taken)
	p.next = taken

	if got := takeFrom(t, p); got == taken {
		t.Errorf("port %d was given while something listens there on every address", got)
	}
}
