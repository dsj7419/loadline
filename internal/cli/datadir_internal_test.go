package cli

import (
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/datadir"
)

// What the server and the status line write in the data directory must be
// what the data directory's check takes for Loadline's own.
func TestDataDir_OwnsWhatTheServerAndTheTapWrite(t *testing.T) {
	for _, name := range []string{logName, logName + ".1", logName + ".2", ensureStampName, openStampName} {
		if !datadir.Owns(name) {
			t.Errorf("datadir.Owns(%q) = false, want true", name)
		}
	}
}

// noteDroppedSpoolEvents says nothing when a spool secured in place dropped no
// events, and names the count, in the singular or the plural, when it dropped
// some.
func TestNoteDroppedSpoolEvents(t *testing.T) {
	for _, tt := range []struct {
		dropped int
		want    string
	}{
		{0, ""},
		{1, "1 waiting hook event was dropped"},
		{2, "2 waiting hook events were dropped"},
	} {
		var buf strings.Builder
		noteDroppedSpoolEvents(&printer{w: &buf}, tt.dropped)
		got := buf.String()
		if tt.want == "" && got != "" {
			t.Errorf("noteDroppedSpoolEvents(%d) = %q, want nothing", tt.dropped, got)
		}
		if tt.want != "" && !strings.Contains(got, tt.want) {
			t.Errorf("noteDroppedSpoolEvents(%d) = %q, want it to contain %q", tt.dropped, got, tt.want)
		}
	}
}
