package procwatch_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/procwatch"
)

func TestWatch_SeesAProcessExit(t *testing.T) {
	child := exetest.Start(t)
	process, err := procwatch.Watch(child.PID())
	if err != nil {
		t.Fatalf("Watch = %v", err)
	}
	defer process.Close()

	if exited, err := process.Exited(); exited || err != nil {
		t.Errorf("Exited = %v, %v while the process runs; want false", exited, err)
	}
	child.End()
	if exited, err := process.Exited(); !exited || err != nil {
		t.Errorf("Exited = %v, %v once the process has ended; want true", exited, err)
	}
}

func TestRuns(t *testing.T) {
	running, gone := exetest.Start(t), exetest.Start(t)
	gone.End()
	fails := func(err error) procwatch.WatchFunc {
		return func(pid int) (*procwatch.Process, error) { return nil, fmt.Errorf("open process %d: %w", pid, err) }
	}
	for name, tt := range map[string]struct {
		watch procwatch.WatchFunc
		pid   int
		want  bool
	}{
		"a process that runs":                {pid: running.PID(), want: true},
		"a process that has exited":          {pid: gone.PID()},
		"a process that cannot be watched":   {watch: fails(procwatch.ErrCannotWatch), pid: gone.PID(), want: true},
		"a process that watching failed for": {watch: fails(errors.New("no handles left")), pid: running.PID()},
	} {
		t.Run(name, func(t *testing.T) {
			if got := tt.watch.Runs(tt.pid); got != tt.want {
				t.Errorf("Runs = %v, want %v", got, tt.want)
			}
		})
	}
}
