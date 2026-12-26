package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"
)

// SecureIfPresent secures the data directory whenever os.Stat does not say
// plainly that it is missing: a locked folder whose parent the user cannot list
// is reported as access denied, and skipping the repair then would skip it
// exactly when it is needed.
func TestPresent(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want bool
	}{
		{"it is there", nil, true},
		{"it is not there", fs.ErrNotExist, false},
		{"not there, wrapped", fmt.Errorf("stat the data directory: %w", fs.ErrNotExist), false},
		{"access is denied", fs.ErrPermission, true},
		{"some other error", errors.New("the drive fell asleep"), true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := present(tt.err); got != tt.want {
				t.Errorf("present(%v) = %t, want %t", tt.err, got, tt.want)
			}
		})
	}
}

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
