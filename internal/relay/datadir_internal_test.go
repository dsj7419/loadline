package relay

import (
	"testing"

	"github.com/dsj7419/loadline/internal/datadir"
)

// What the status line writes in the data directory must be what the data
// directory's check takes for Loadline's own.
func TestDataDir_OwnsWhatTheTapWrites(t *testing.T) {
	if !datadir.Owns(ensureStampName) {
		t.Errorf("datadir.Owns(%q) = false, want true", ensureStampName)
	}
}
