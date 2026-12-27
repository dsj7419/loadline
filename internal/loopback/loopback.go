// Package loopback takes a port of the loopback address for a server, or says
// why it cannot be had.
package loopback

import (
	"context"
	"net"

	"github.com/dsj7419/loadline/internal/wire"
)

// Listen takes port, on the loopback address alone. When it cannot, InUse and
// Denied tell why.
func Listen(ctx context.Context, port int) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(ctx, "tcp", wire.ListenAddress(port))
}

// Try reports why no server could listen on port, or nil when one could. It
// listens there itself for a moment, in which a server that starts finds the
// port taken.
func Try(ctx context.Context, port int) error {
	listener, err := Listen(ctx, port)
	if err != nil {
		return err
	}
	return listener.Close()
}
