//go:build unix

package fakeclaude_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fakeclaude"
)

func TestMain_CountsInterruptsUntilTheStopFileIsThere(t *testing.T) {
	dir := t.TempDir()
	report, ready, stop := filepath.Join(dir, "report"), filepath.Join(dir, "ready"), filepath.Join(dir, "stop")
	cmd := command(t, fakeclaude.Install(t, t.TempDir()), []string{
		fakeclaude.ReportVar + "=" + report, fakeclaude.ReadyVar + "=" + ready, fakeclaude.CountUntilVar + "=" + stop,
	})
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, ready)
	for n := 1; n <= 2; n++ {
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		waitFor(t, fakeclaude.InterruptFile(ready, n))
	}

	if err := os.WriteFile(stop, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := cmd.Wait(); err != nil {
		t.Fatalf("the stand-in ended with %v, want exit code 0", err)
	}
	if got := fakeclaude.ReadReport(t, report).Interrupts; got != 2 {
		t.Errorf("it counted %d interrupts, want 2", got)
	}
}
