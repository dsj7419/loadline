package launch_test

import (
	"io"
	"os"
	"os/exec"
	"slices"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/launch"
	"github.com/dsj7419/loadline/internal/launch/launchtest"
)

func TestSpawnDetached_StartsTheProgramAndReturnsAtOnce(t *testing.T) {
	c := launchtest.Expect(t, true)
	args := []string{"serve", "--no-open", "a & b"}

	started := time.Now()
	err := launch.SpawnDetached(exetest.Path(t), args...)
	took := time.Since(started)

	if err != nil {
		t.Fatalf("SpawnDetached: %v", err)
	}
	// The program waits to be released, so a SpawnDetached that waited for
	// it would have taken the whole hold limit.
	if took > launchtest.HoldLimit/3 {
		t.Errorf("SpawnDetached took %v, want it to return while the program runs", took)
	}
	report := c.Read(t)
	if c.Exited() {
		t.Error("the program exited before it was released")
	}
	if !slices.Equal(report.Args, args) {
		t.Errorf("the program got arguments %q, want %q", report.Args, args)
	}
	launchtest.AssertInHome(t, report)
	if !report.Detached {
		t.Error("the program is attached to its spawner's console or session, want it detached")
	}
	if report.Hidden != wantServerHidden {
		t.Errorf("the program started hidden = %v, want %v", report.Hidden, wantServerHidden)
	}
}

// A hook's standard streams are pipes that Claude Code reads to their end.
// A server that kept them would hold the hook open for as long as it runs.
func TestSpawnDetached_KeepsNoneOfTheSpawnersStreams(t *testing.T) {
	c := launchtest.Expect(t, true)
	t.Setenv(launchtest.HelperEnv, launchtest.AsSpawner)
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readEnd.Close() })
	spawner := exec.CommandContext(t.Context(), exetest.Path(t)) //nolint:gosec // G204: the test binary itself
	spawner.Stdout, spawner.Stderr = writeEnd, writeEnd
	if err := spawner.Start(); err != nil {
		t.Fatalf("start the spawner: %v", err)
	}
	// exec watches the test's context until the spawner is waited for, so a
	// test that fails before it waits must still wait, or the watch outlives
	// the test.
	wait := sync.OnceValue(spawner.Wait)
	t.Cleanup(func() { _ = wait() })
	_ = writeEnd.Close()
	output := make(chan []byte, 1)
	go func() {
		data, _ := io.ReadAll(readEnd)
		output <- data
	}()

	select {
	case got := <-output:
		if string(got) != "spawned\n" {
			t.Errorf("the spawner wrote %q, want it to report the spawn", got)
		}
	case <-time.After(launchtest.HoldLimit / 3):
		t.Fatal("the spawner's output stayed open after it exited: the program it spawned holds it")
	}
	if err := wait(); err != nil {
		t.Errorf("the spawner failed: %v", err)
	}
	c.Read(t)
	if c.Exited() {
		t.Error("the spawned program exited before it was released, so the test proves nothing")
	}
}

func TestSpawnDetached_FailsForAMissingProgram(t *testing.T) {
	missing := exetest.Path(t) + "-missing"

	if err := launch.SpawnDetached(missing); err == nil {
		t.Error("SpawnDetached of a missing program succeeded, want an error")
	}
}

// A browser may run on for a while after it has said it is exiting, as a
// race-enabled binary on a loaded machine does, so a test's end waits on
// reaped rather than on the browser saying so. That holds only if reaped is
// closed once the reaper has waited for the browser, and never before.
func TestStartWindowed_ClosesReapedOnlyOnceTheBrowserHasExited(t *testing.T) {
	// Registered first, so that it runs last, once the child's own cleanup
	// has waited on reaped. This browser lingers past goleak's retries, so a
	// reaper still waiting for it is found.
	t.Cleanup(func() { goleak.VerifyNone(t) })
	c := launchtest.Expect(t, false)
	t.Setenv(launchtest.LingerEnv, "1")

	if err := c.Started(launch.StartWindowed(exetest.Path(t))); err != nil {
		t.Fatalf("StartWindowed: %v", err)
	}

	c.Read(t)
	c.WaitExit(t)
	// With LingerEnv, the browser runs on once it has said it is exiting, so
	// nothing can have reaped it yet: a reaped already closed was closed
	// without waiting for it.
	select {
	case <-c.Reaped:
		t.Fatalf("reaped was closed while %s still runs", c.Process())
	default:
	}
}
