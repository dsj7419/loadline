package daemon_test

import (
	"errors"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/server/servertest"
)

// droppedNotes returns the lines of the log that note events dropped from the
// spool.
func droppedNotes(t *testing.T, f *serveFixture) []string {
	t.Helper()
	return slices.DeleteFunc(logLines(t, f), func(line string) bool { return !strings.Contains(line, " dropped=") })
}

// The log alone says that others could write to the spool, whatever becomes of the
// server that found it so.
func TestServe_NotesTheEventsItDroppedHoweverItEnds(t *testing.T) {
	refused := errors.New("securing failed")
	for name, tt := range map[string]struct {
		arrange func(t *testing.T, f *serveFixture)
		secured error
		fails   bool
	}{
		"another Loadline serves": {arrange: func(_ *testing.T, f *serveFixture) { f.Start() }},
		"another program holds the port": {fails: true, arrange: func(t *testing.T, f *serveFixture) {
			t.Helper()
			servertest.ServeOn(t, f.Port, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, `{"app":"something-else"}`)
			})
		}},
		"the token file holds no token": {fails: true, arrange: func(t *testing.T, f *serveFixture) {
			t.Helper()
			if err := os.WriteFile(f.Paths.TokenFile, []byte("none"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		"securing fails after the drop": {fails: true, secured: refused, arrange: func(*testing.T, *serveFixture) {}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)
			f.Token()
			tt.arrange(t, f)
			o := f.Options()
			o.DropWhileSecuring(3, tt.secured)

			err := serveOnce(t, o)

			switch {
			case errors.Is(err, daemon.ErrAlreadyServing):
				// No failure: it left the port to the server that has it.
				if tt.fails {
					t.Errorf("Serve: %v; want it to fail", err)
				}
			case (err != nil) != tt.fails:
				t.Errorf("Serve: %v; want it to fail: %t", err, tt.fails)
			}
			notes := droppedNotes(t, f)
			if len(notes) != 1 || !strings.Contains(notes[0], "level=WARN") || !strings.HasSuffix(notes[0], " dropped=3") {
				t.Errorf("the log notes %q, want the 3 dropped events once", notes)
			}
		})
	}
}

func TestServe_NotesTheEventsItDroppedOnceWhenItServes(t *testing.T) {
	for name, tt := range map[string]struct{ dropped, notes int }{
		"one dropped":  {dropped: 1, notes: 1},
		"none dropped": {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newServeFixture(t)

			f.Start(func(o *daemon.Options) { o.DropWhileSecuring(tt.dropped, nil) }).Stop(t)

			if notes := droppedNotes(t, f); len(notes) != tt.notes {
				t.Errorf("the log notes %q, want %d lines", notes, tt.notes)
			}
		})
	}
}
