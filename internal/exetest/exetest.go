// Package exetest has a process of a test binary stand in for a loadline, or for
// another program.
//
// Run, Start and Serve start one that only runs, as a hook or the server runs
// the installed binary. Windows will neither replace nor delete an executable
// that is running, and install and the server must cope with that. A package
// whose tests use them calls Hold first thing in its TestMain, so that a copy
// they start waits instead of running the tests.
//
// As has one play a part that the package's tests define, for what needs a
// process of its own, such as a limit that the system puts on a whole process. A
// package whose tests use it calls Play in the same place.
package exetest

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/filetest"
)

// readyEnv names a file a copy creates once it runs. Its presence in the
// environment is what makes the test binary a copy. listenEnv, when set,
// names the loopback port a copy listens on before it says it runs. partEnv
// names the part that a process plays.
const (
	readyEnv  = "LOADLINE_EXETEST_READY"
	listenEnv = "LOADLINE_EXETEST_LISTEN"
	partEnv   = "LOADLINE_EXETEST_PART"
)

// startPatience bounds how long Run waits for a copy to start, which on a
// loaded machine, with an antivirus scanning the new executable, can take
// seconds.
const startPatience = 30 * time.Second

// Hold returns at once, unless Run, Start or Serve started this process as
// a copy. Then it listens, when Serve asked it to, says the copy runs, and
// waits until its test kills it.
func Hold() {
	ready := os.Getenv(readyEnv)
	if ready == "" {
		return
	}
	var listener net.Listener
	if port := os.Getenv(listenEnv); port != "" {
		var err error
		if listener, err = (&net.ListenConfig{}).Listen(context.Background(), "tcp", net.JoinHostPort("127.0.0.1", port)); err != nil {
			fmt.Fprintf(os.Stderr, "listen on port %s: %v\n", port, err)
			os.Exit(1)
		}
	}
	if err := os.WriteFile(ready, nil, 0o600); err != nil { //nolint:gosec // G703: ready is a path in the parent test's temp dir
		fmt.Fprintf(os.Stderr, "say the copy runs: %v\n", err)
		os.Exit(1)
	}
	time.Sleep(time.Hour)
	// Held to the end: a listener nothing refers to may be closed when it
	// is collected.
	runtime.KeepAlive(listener)
	os.Exit(0)
}

// Play returns at once, unless As gave this process one of parts to play. Then
// it plays it and ends the process with the exit code that the part returns.
func Play(parts map[string]func() (exitCode int)) {
	if play, found := parts[os.Getenv(partEnv)]; found {
		os.Exit(play())
	}
}

// NoExitDelay has a process of a test binary that is built with the race
// detector exit at once. It would first wait a second for races in what still
// runs, and some tests start such processes by the hundred. As includes it; a
// stand-in for claude plays no part and needs it by itself.
const NoExitDelay = "GORACE=atexit_sleep_ms=0"

// As returns what a process of the test binary needs in its environment to play
// part and to end as another program would, at once and without a word. A program
// that starts the process for the test, such as a shell, hands it on.
func As(t *testing.T, part string) []string {
	t.Helper()
	env := []string{NextPart(part), NoExitDelay}
	// Built for coverage, it would say on stderr that it has no folder for its
	// counters. go test has one for the test, and counts all it finds there. A
	// test binary that is run by hand has none.
	if testing.CoverMode() != "" {
		counters := os.Getenv("GOCOVERDIR")
		if counters == "" {
			counters = t.TempDir()
		}
		env = append(env, "GOCOVERDIR="+counters)
	}
	return env
}

// NextPart is what a process that plays a part adds to its own environment, for
// one that it starts to play part. The rest is in there already, from As.
func NextPart(part string) string { return partEnv + "=" + part }

// Path returns where the running test binary is.
func Path(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("find the test binary: %v", err)
	}
	return exe
}

// Run writes the test binary to path, creating its folder, starts the copy
// and waits until it runs. The test's end kills that process, the one Run
// started and no other, and waits for it to exit. Run returns the binary's
// bytes.
func Run(t *testing.T, path string) []byte {
	t.Helper()

	binary := writeCopy(t, path)
	start(t, path)
	return binary
}

// Serve writes the test binary to path, as Run does, and starts the copy
// listening on port of the loopback interface, as a server does, and
// returns it once it listens. The test's end ends it, unless the test has.
func Serve(t *testing.T, path string, port int) *Process {
	t.Helper()

	writeCopy(t, path)
	return start(t, path, listenEnv+"="+strconv.Itoa(port))
}

// writeCopy writes the test binary to path, creating its folder, and
// returns its bytes.
func writeCopy(t *testing.T, path string) []byte {
	t.Helper()

	binary := filetest.Read(t, Path(t))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("create the folder of %s: %v", path, err)
	}
	if err := os.WriteFile(path, binary, 0o700); err != nil { //nolint:gosec // G306: the copy must be executable
		t.Fatalf("write %s: %v", path, err)
	}
	return binary
}

// Process is a copy of the test binary that Start started. It waits until
// its test ends it.
type Process struct {
	cmd *exec.Cmd
	// exited is closed once the copy has exited, and waited for: err is
	// what Wait said, and stderr what the copy wrote there.
	exited chan struct{}
	err    error
	stderr bytes.Buffer
	ended  sync.Once
}

// Start starts the test binary itself as a copy that waits, as Run does,
// without writing it anywhere, and returns it once it runs. The test's end
// ends it, unless the test has.
func Start(t *testing.T) *Process {
	t.Helper()

	return start(t, Path(t))
}

// PID is the copy's process ID.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// End kills the copy, the process Start started and no other, and waits for
// it to exit.
func (p *Process) End() {
	p.ended.Do(func() {
		_ = p.cmd.Process.Kill()
		<-p.exited
	})
}

// start starts the binary at path as a copy, with env added to the test's
// environment, and waits until it runs. The test's end ends it.
func start(t *testing.T, path string, env ...string) *Process {
	t.Helper()

	ready := filepath.Join(t.TempDir(), "ready")
	process := &Process{cmd: exec.CommandContext(context.Background(), path, "-test.run=^$"), exited: make(chan struct{})}
	process.cmd.Env = append(append(os.Environ(), env...), readyEnv+"="+ready)
	process.cmd.Stderr = &process.stderr
	if err := process.cmd.Start(); err != nil {
		t.Fatalf("start %s: %v", path, err)
	}
	go func() {
		process.err = process.cmd.Wait()
		close(process.exited)
	}()
	t.Cleanup(process.End)
	deadline := time.Now().Add(startPatience)
	for {
		if _, err := os.Stat(ready); err == nil {
			return process
		}
		select {
		case <-process.exited:
			t.Fatalf("the copy at %s exited before it ran (%v): %s", path, process.err, process.stderr.String())
		case <-time.After(10 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatalf("the copy at %s did not start within %s; does its TestMain call exetest.Hold?", path, startPatience)
		}
	}
}
