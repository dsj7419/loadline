package spool

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// Windows answers "access denied" for a folder that is being removed.
func TestSpool_PutWaitsAMomentForAFolderThatIsBeingRemoved(t *testing.T) {
	for name, passes := range map[string]bool{"it goes": true, "it stays": false} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "loadline")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			s := Queue{Dir: filepath.Join(dir, "spool")}
			release := fspermtest.DeletePending(t, dir)
			var err error

			waited := deadlinetest.Waited(t, func() {
				if passes {
					time.AfterFunc(putBudget/2, release)
				}
				err = s.Put(hookEvent(t))
			})

			if passes && (err != nil || waited < putBudget/2) || !passes && !filehold.Transient(err) || waited > putBudget {
				t.Errorf("Put = %v after %v; want it to wait for the folder, and for %v at most", err, waited, putBudget)
			}
		})
	}
}
