package cli_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/waittest"
	"github.com/dsj7419/loadline/internal/wire"
)

// dataDirHoldsMarker reports whether any file under dir holds marker, and
// names the first that does.
func dataDirHoldsMarker(t *testing.T, dir, marker string) (string, bool) {
	t.Helper()
	found := ""
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return err
		}
		data, err := os.ReadFile(path) //nolint:gosec // G122: the data directory is the test's own temporary tree
		if err != nil {
			return err
		}
		if bytes.Contains(data, []byte(marker)) {
			found = path
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return found, found != ""
}

// A session name is shown on the page and by loadline status, whether it comes
// in on a status line or in the poll, but it is never written to the data
// directory: it may be a title Claude Code summarized from the user's first
// prompt.
func TestServe_ShowsASessionNameButKeepsItOffDisk(t *testing.T) {
	const marker = "quartz-lantern-on-the-quay"
	f := statusFixture(t, `[{"configDir":"~/.claude","label":"Main"}]`)
	f.Claude.SetAgents(f.DefaultDir(), fmt.Sprintf(
		`[{"sessionId":"polled","kind":"interactive","pid":101,"status":"busy","name":%q,"cwd":"/p","startedAt":1795299000000}]`, marker))
	r := f.Start()
	f.Send(wire.StatusPath, f.Envelope(protocol.KindStatus, f.DefaultDir(), t0, fmt.Sprintf(
		`{"session_id":"lined","session_name":%q,"model":{"id":"claude-opus-5-5","display_name":"Opus 5.5"}}`, marker)))

	waittest.For(t, "both sessions named on the page", func() bool {
		lined, okL := daemontest.SessionByID(f.Snapshot(), "lined")
		polled, okP := daemontest.SessionByID(f.Snapshot(), "polled")
		return okL && okP && lined.Name == marker && polled.Name == marker
	})
	if got := runStatus(t); got.code != 0 || !strings.Contains(got.stdout, marker) {
		t.Errorf("loadline status = %d, stdout does not show the session name:\n%s", got.code, got.stdout)
	}

	// Stopping flushes and closes the history, so a name that persistence
	// would have kept is on disk by now if it is kept at all.
	r.Stop(t)
	// The sessions themselves were written, so the history did run the store:
	// the name's absence is because it is never stored, not because nothing was.
	if db, err := os.ReadFile(f.Paths.DBFile); err != nil || !bytes.Contains(db, []byte("polled")) {
		t.Fatalf("the history does not hold the session that was recorded (%v); the test would prove nothing", err)
	}
	if path, held := dataDirHoldsMarker(t, f.Paths.DataDir, marker); held {
		t.Errorf("%s holds the session name, want it kept in memory only", path)
	}
}
