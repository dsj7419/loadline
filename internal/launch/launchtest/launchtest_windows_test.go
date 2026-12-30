package launchtest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

func TestChildRead_WaitsOutTheRenameThatPublishedTheReport(t *testing.T) {
	c := &Child{report: filepath.Join(t.TempDir(), "report.json")}
	if err := writeReport(c.report, Report{PID: 4242}); err != nil {
		t.Fatalf("write the report: %v", err)
	}
	release := fspermtest.HoldAsRenaming(t, c.report)
	if _, err := os.ReadFile(c.report); !fspermtest.IsSharingViolation(err) {
		t.Fatalf("reading a held report gave %v, want the sharing violation this test is about", err)
	}

	// The timer runs out only while the read waits.
	var report Report
	deadlinetest.Waited(t, func() {
		time.AfterFunc(20*time.Millisecond, release)
		report = c.Read(t)
	})

	if report.PID != 4242 {
		t.Errorf("read the report as %+v, want the one written", report)
	}
}
