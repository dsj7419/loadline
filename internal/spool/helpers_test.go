package spool_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/dsj7419/loadline/internal/protocol"
)

var (
	t0        = time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)
	configDir = filepath.Join(os.TempDir(), "loadline-spool-test", ".claude")
)

// envelopeAt returns a valid hook envelope for session s<i>, stamped at.
func envelopeAt(i int, at time.Time) protocol.Envelope {
	return protocol.Envelope{
		V:         protocol.SchemaVersion,
		ID:        fmt.Sprintf("%016x", i),
		Kind:      protocol.KindHook,
		At:        at,
		ConfigDir: configDir,
		PID:       4242,
		Payload:   json.RawMessage(fmt.Sprintf(`{"session_id":"s%d","hook_event_name":"Stop"}`, i)),
	}
}
