package serverclient_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/wire"
)

const tokenHeader = "X-Loadline-Token" //nolint:gosec // G101: the name of the header, not a credential

var (
	testToken = []byte("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	t0        = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)
	configDir = filepath.Join(os.TempDir(), "loadline-serverclient-test", ".claude")
)

func hookEnvelope() protocol.Envelope {
	return protocol.Envelope{
		V:         protocol.SchemaVersion,
		ID:        "0000000000000001",
		Kind:      protocol.KindHook,
		At:        t0,
		ConfigDir: configDir,
		PID:       4242,
		Payload:   json.RawMessage(`{"session_id":"s1","hook_event_name":"Stop"}`),
	}
}

func startServer(t *testing.T, h http.Handler) string {
	t.Helper()
	ts, _ := servertest.Unstarted(t)
	ts.Config.Handler = h
	ts.Start()
	return ts.URL
}

// startHungServer answers each request only after hold, with a 200 and no body,
// or not at all once its client gives up or the test ends. The handler reads
// the body first: only then does the server notice a client hanging up.
func startHungServer(t *testing.T, hold time.Duration) string {
	t.Helper()
	release := make(chan struct{})
	url := startServer(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-time.After(hold):
		case <-r.Context().Done():
		case <-release:
		}
	}))
	// Registered after the server's own cleanup, so it runs first and the
	// server's Close does not wait on a held request.
	t.Cleanup(func() { close(release) })
	return url
}

func closedPortURL(t *testing.T) string {
	t.Helper()
	return wire.BaseURL(porttest.Free(t))
}
