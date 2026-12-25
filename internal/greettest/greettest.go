// Package greettest has a program that greets whoever connects to it, as a
// mail server does, for tests of what Loadline makes of one that has a port.
package greettest

import (
	"context"
	"io"
	"net"
	"net/http/httptrace"
	"testing"
	"time"
)

// patience bounds the wait for a client to drop a connection that greeted it.
const patience = 30 * time.Second

// Unheard has listener greet whoever connects, until the test ends, and
// returns a context in which net/http's client never hears it. The client
// drops a connection that speaks before the request is on it, and tells no
// hook of what was said. In that context each request waits for the client to
// have done so, which happens otherwise only now and then.
func Unheard(t *testing.T, listener net.Listener) context.Context {
	t.Helper()
	t.Cleanup(func() { _ = listener.Close() })
	dropped := make(chan struct{})
	ended := t.Context().Done()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = io.WriteString(conn, "220 mail.example ESMTP ready\r\n")
				_, _ = io.Copy(io.Discard, conn)
				select {
				case dropped <- struct{}{}:
				case <-ended:
				}
			}()
		}
	}()
	return httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{
		GotConn: func(got httptrace.GotConnInfo) {
			if got.Conn.RemoteAddr().String() != listener.Addr().String() {
				return
			}
			select {
			case <-dropped:
			case <-time.After(patience):
				t.Error("the client kept a connection that spoke before it was asked")
			}
		},
	})
}
