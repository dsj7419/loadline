package datadir

import (
	"strings"
	"testing"
)

// DroppedSpoolNote names the count, in the singular or the plural, and says
// nothing when a spool secured in place dropped no events.
func TestDroppedSpoolNote(t *testing.T) {
	for _, tt := range []struct {
		dropped int
		want    string
	}{
		{0, ""},
		{1, "1 waiting hook event was dropped"},
		{2, "2 waiting hook events were dropped"},
	} {
		got := DroppedSpoolNote(tt.dropped)
		if tt.want == "" && got != "" {
			t.Errorf("DroppedSpoolNote(%d) = %q, want nothing", tt.dropped, got)
		}
		if tt.want != "" && !strings.Contains(got, tt.want) {
			t.Errorf("DroppedSpoolNote(%d) = %q, want it to contain %q", tt.dropped, got, tt.want)
		}
	}
}
