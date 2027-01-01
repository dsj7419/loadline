package daemon_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// soExclusiveAddrUse is Winsock's SO_EXCLUSIVEADDRUSE, the complement of
// SO_REUSEADDR.
const soExclusiveAddrUse = ^windows.SO_REUSEADDR

// listenExclusively holds every address of a free port the way a program
// that binds exclusively does: a loopback bind of that port then fails with
// WSAEACCES, as it does for a port in a range Windows has reserved. Only a
// wildcard holder has that effect; an exclusive loopback holder gives
// WSAEADDRINUSE instead.
//
// A wildcard listen by a newly built test binary makes Windows Defender
// Firewall ask, interactively, whether to let it accept connections, and
// leaves a rule behind for each answer. So it runs only in CI (which sets
// CI=true); listenRefusal's own test covers the message everywhere.
func listenExclusively(t *testing.T) int {
	t.Helper()
	if os.Getenv("CI") != "true" {
		skiptest.OutsideCI(t, "binds a wildcard address, which raises an interactive Windows Defender Firewall prompt on a developer machine")
	}
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var setErr error
		if err := c.Control(func(fd uintptr) {
			setErr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, soExclusiveAddrUse, 1)
		}); err != nil {
			return err
		}
		return setErr
	}}
	l, err := lc.Listen(context.Background(), "tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatalf("exclusive listen: %v", err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return hermetictest.PortOf(t, l.Addr())
}

func TestServe_PortReservedOrHeldExclusivelyNamesThePort(t *testing.T) {
	for _, demo := range []bool{false, true} {
		t.Run(fmt.Sprintf("demo %v", demo), func(t *testing.T) {
			f := newServeFixture(t)
			f.Port = listenExclusively(t)
			o := f.Options()
			o.Demo = demo

			err := daemon.Serve(t.Context(), o)

			want := fmt.Sprintf("port %d is reserved by Windows or held exclusively by another program; "+
				"pass --port to use another", f.Port)
			if !says(err, want) {
				t.Errorf("Serve: %v, want %q", err, want)
			}
		})
	}
}

// A hook or a server that outlived an upgrade still runs the binary it moved
// aside, which Windows will not let anything delete. A server that starts
// meanwhile leaves that binary for later, without a word, and serves.
func TestServe_StartsWhileAnAsideBinaryStillRuns(t *testing.T) {
	f := newServeFixture(t)
	aside := filepath.FromSlash(selfinstall.Path(f.Paths.DataDir)) + ".old"
	exetest.Run(t, aside)

	r := f.Start()
	f.Snapshot()
	r.Stop(t)

	if _, err := os.Lstat(aside); err != nil {
		t.Errorf("the server removed %s, which still runs: %v", aside, err)
	}
	if log := f.LogText(); strings.Contains(log, removedMessage) || strings.Contains(log, "level=WARN") {
		t.Errorf("log tells of the binary that still runs:\n%s", log)
	}
}
