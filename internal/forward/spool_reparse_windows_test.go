package forward_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/protocol"
)

// A spool directory that is a reparse point — a junction or a symbolic link —
// is refused by both Put and Drain, so that neither writes, reads nor removes
// through a link whatever opened the spool. This is the forward package's own
// line of defense, below the one datadir.Make makes when it secures the data
// directory.
func TestSpool_RefusesADirectoryThatIsAReparsePoint(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "spool")
	fspermtest.Junction(t, link, target)
	spool := forward.Spool{Dir: link}

	t.Run("Put", func(t *testing.T) {
		err := spool.Put(envelopeAt(1, t0))
		if err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Fatalf("Put into a junction spool = %v, want it refused as a link", err)
		}
	})

	t.Run("Drain", func(t *testing.T) {
		_, err := spool.Drain(func(protocol.Envelope) error { return nil })
		if err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Fatalf("Drain of a junction spool = %v, want it refused as a link", err)
		}
	})

	if entries, err := os.ReadDir(target); err != nil || len(entries) > 0 {
		t.Errorf("the junction's target holds %v, %v; want nothing written through the link", entries, err)
	}
}
