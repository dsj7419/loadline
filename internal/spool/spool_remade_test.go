package spool

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/protocol"
	"github.com/dsj7419/loadline/internal/vartest"
)

func hookEvent(t *testing.T) protocol.Envelope {
	t.Helper()
	return protocol.Envelope{
		V: protocol.SchemaVersion, ID: "00000000000000a3", Kind: protocol.KindHook,
		At: time.Date(2026, time.November, 23, 9, 0, 0, 0, time.UTC), ConfigDir: t.TempDir(),
		Payload: json.RawMessage(`{"session_id":"s1","hook_event_name":"Stop"}`),
	}
}

// A run of Loadline that makes an empty data directory anew removes it first, and one
// that makes the spool anew moves it aside. Either can come while a hook puts its event.
func TestSpool_PutsAgainOnceItsFolderIsGone(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "loadline")
	s := Queue{Dir: filepath.Join(dir, "spool")}
	tries := 0
	vartest.Set(t, &testHookBeforePublish, func() {
		if tries++; tries == 1 {
			if err := os.Rename(dir, dir+"-moved"); err != nil {
				t.Error(err)
			}
		}
	})

	if err := s.Put(hookEvent(t)); err != nil || tries != 2 {
		t.Fatalf("Put = %v after %d tries; want nil after 2", err, tries)
	}

	if names := filetest.Names(t, s.Dir); len(names) != 1 {
		t.Errorf("the spool holds %v; want the event alone", names)
	}
}
