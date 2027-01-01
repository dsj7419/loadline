package cli_test

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/token"
)

// hangBound is how long a wait in these tests lasts before the run is taken
// to have hung. It decides nothing: each wait ends as soon as what it waits
// for holds.
const hangBound = 30 * time.Second

func receiveWithin[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(hangBound):
		t.Fatalf("nothing received within %v", hangBound)
		var zero T
		return zero
	}
}

// stopHome points Loadline at a home of its own, and returns it.
func stopHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	return home
}

// writeConfigPort writes a config into home that names port.
func writeConfigPort(t *testing.T, home string, port int) {
	t.Helper()
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, port, filepath.Join(home, "no-claude"))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

// installToken creates the token of the installation in home.
func installToken(t *testing.T, home string) []byte {
	t.Helper()
	token, err := token.Ensure(filepath.Join(home, "token"))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestRunStop_ExitCodes(t *testing.T) {
	t.Run("stopped", func(t *testing.T) {
		home := stopHome(t)
		fake := servertest.Start(t, servertest.Ours(installToken(t, home)), servertest.Late)
		writeConfigPort(t, home, fake.Port)

		got := run(t, "stop")

		want := fmt.Sprintf("Stopped the Loadline server on port %d. A running Claude Code session starts it again within 30 seconds.\n", fake.Port)
		if got.code != 0 || got.stdout != want || got.stderr != "" {
			t.Errorf("stop = %d, stdout %q, stderr %q; want 0 and %q", got.code, got.stdout, got.stderr, want)
		}
		if !exited(t, fake.Process.PID()) {
			t.Error("stop exited 0 while the server's process still runs")
		}
	})

	t.Run("--port names another than the configured one", func(t *testing.T) {
		home := stopHome(t)
		writeConfigPort(t, home, porttest.Free(t))
		fake := servertest.Start(t, servertest.Ours(installToken(t, home)))

		if got := run(t, "stop", "--port", fmt.Sprint(fake.Port)); got.code != 0 || fake.StopsAsked() != 1 {
			t.Errorf("stop --port %d = %d, stderr %q, and %d stop requests; want 0 and the one", fake.Port, got.code, got.stderr, fake.StopsAsked())
		}
	})

	t.Run("nothing answers", func(t *testing.T) {
		port := porttest.Free(t)
		writeConfigPort(t, stopHome(t), port)

		got := run(t, "stop")

		if want := fmt.Sprintf("No Loadline server is running on port %d.\n", port); got.code != 0 || got.stdout != want || got.stderr != "" {
			t.Errorf("stop = %d, stdout %q, stderr %q; want 0 and %q", got.code, got.stdout, got.stderr, want)
		}
	})

	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotFound} {
		t.Run(fmt.Sprintf("an earlier server, %d", status), func(t *testing.T) {
			home := stopHome(t)
			fake := servertest.Start(t, servertest.Ours(installToken(t, home)), servertest.Earlier(status))
			writeConfigPort(t, home, fake.Port)

			got := run(t, "stop")

			if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, "loadline open") || !strings.Contains(got.stderr, "earlier version") {
				t.Errorf("stop = %d, stdout %q, stderr %q; want 1 and how to end it", got.code, got.stdout, got.stderr)
			}
			if !fake.Answers() {
				t.Error("the earlier server stopped answering, want it left running")
			}
		})
	}

	t.Run("another installation's server", func(t *testing.T) {
		home := stopHome(t)
		installToken(t, home)
		fake := servertest.Start(t, servertest.Ours(servertest.Token(2)))
		writeConfigPort(t, home, fake.Port)

		got := run(t, "stop")

		want := fmt.Sprintf("loadline: the server on port %d did not take this installation's token: it belongs to another installation, and was left running\n", fake.Port)
		if got.code != 1 || got.stderr != want {
			t.Errorf("stop = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
		}
	})

	t.Run("still running", func(t *testing.T) {
		cli.SetStopWait(t, 100*time.Millisecond)
		home := stopHome(t)
		fake := servertest.Start(t, servertest.Ours(installToken(t, home)), func(f *servertest.Server) { f.KeepsProcess = true })
		writeConfigPort(t, home, fake.Port)

		got := run(t, "stop")

		want := fmt.Sprintf("loadline: the server on port %d was asked to stop, but its process %d still runs after 100ms; run loadline stop again in a moment\n",
			fake.Port, fake.Process.PID())
		if got.code != 1 || got.stderr != want {
			t.Errorf("stop = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
		}
	})

	t.Run("failed", func(t *testing.T) {
		home := stopHome(t)
		fake := servertest.Start(t, servertest.Ours(installToken(t, home)), func(f *servertest.Server) { f.Refuse = http.StatusInternalServerError })
		writeConfigPort(t, home, fake.Port)

		got := run(t, "stop")

		if prefix := fmt.Sprintf("loadline: stop the server on port %d: ", fake.Port); got.code != 1 || !strings.HasPrefix(got.stderr, prefix) ||
			!strings.Contains(got.stderr, "500") || !strings.HasSuffix(got.stderr, "; run loadline doctor to check the server\n") {
			t.Errorf("stop = %d, stderr %q; want 1, the server's answer and what to run", got.code, got.stderr)
		}
	})

	t.Run("a process that cannot be watched", func(t *testing.T) {
		cli.CannotWatchProcesses(t)
		home := stopHome(t)
		fake := servertest.Start(t, servertest.Ours(installToken(t, home)), func(f *servertest.Server) { f.KeepsProcess = true })
		writeConfigPort(t, home, fake.Port)

		got := run(t, "stop")

		want := fmt.Sprintf("loadline: the server on port %d stopped answering, but its process %d could not be watched to see it exit; "+
			"run loadline doctor to check the server\n", fake.Port, fake.Process.PID())
		if got.code != 1 || got.stderr != want {
			t.Errorf("stop = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
		}
	})

	for name, args := range map[string][]string{
		"a privileged port": {"stop", "--port", "80"},
		"an argument":       {"stop", "now"},
		"an unknown flag":   {"stop", "--force"},
	} {
		t.Run(name, func(t *testing.T) {
			writeConfigPort(t, stopHome(t), porttest.Free(t))

			if got := run(t, args...); got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, "loadline stop") {
				t.Errorf("%q = %d, stdout %q, stderr %q; want 2 and stop's usage", args, got.code, got.stdout, got.stderr)
			}
		})
	}
}

// Stop prints the status a refusal came with, and the reason phrase of its
// status line is whatever answers on the port's own text: escape sequences
// there would retitle the terminal, erase stop's line and write another in
// its place. Stop names the status by its code alone.
func TestRunStop_NamesARefusalByItsCodeAlone(t *testing.T) {
	home := stopHome(t)
	installToken(t, home)
	port := refuseStopWith(t, "HTTP/1.1 500 \x1b]0;title set by the port's holder\a\x1b[2K\x1b[1GStopped the Loadline server.")
	writeConfigPort(t, home, port)

	got := run(t, "stop")

	want := fmt.Sprintf("loadline: stop the server on port %d: post /api/stop: the server answered 500 Internal Server Error; "+
		"run loadline doctor to check the server\n", port)
	if got.code != 1 || got.stdout != "" || got.stderr != want {
		t.Errorf("stop = %d, stdout %q, stderr %q; want 1 and %q", got.code, got.stdout, got.stderr, want)
	}
}

// refuseStopWith serves a free port that answers health as Loadline does,
// and every other request with statusLine, as a process that took the port
// may: Go's own server writes a reason phrase of its own. It returns the
// port.
func refuseStopWith(t *testing.T, statusLine string) int {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	const health = `{"app":"loadline","version":"0.1.1"}`
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = conn.Close() }()
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, req.Body)
				if req.URL.Path == "/healthz" {
					_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
						len(health), health)
					return
				}
				_, _ = io.WriteString(conn, statusLine+"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			}()
		}
	}()
	return hermetictest.PortOf(t, listener.Addr())
}

// A server busy shutting down or starting may be slow to answer, so stop
// gives its health check 2 s, longer than a hook can wait, before it says
// that no server runs. The server times the wait, from the request's
// arrival until the client gives up (deadlinetest).
func TestRunStop_GivesABusyServerTwoSecondsToAnswer(t *testing.T) {
	home := stopHome(t)
	held := make(chan time.Duration, 1)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &http.Server{ReadHeaderTimeout: hangBound, Handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		arrived := time.Now()
		<-r.Context().Done()
		select {
		case held <- time.Since(arrived):
		default:
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	port := hermetictest.PortOf(t, listener.Addr())
	writeConfigPort(t, home, port)

	got := run(t, "stop")

	if want := fmt.Sprintf("No Loadline server is running on port %d.\n", port); got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("stop = %d, stdout %q, stderr %q; want 0 and %q", got.code, got.stdout, got.stderr, want)
	}
	select {
	case d := <-held:
		deadlinetest.AssertHeldFor(t, "stop's health check", d, 2*time.Second)
	case <-time.After(hangBound):
		t.Fatal("the server saw no health check end")
	}
}

// stop must not create the token: a server that starts later would take
// that one, which no hook holds.
func TestRunStop_NeverCreatesAToken(t *testing.T) {
	assertNoToken := func(t *testing.T, home string) {
		t.Helper()
		if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json"}) {
			t.Errorf("Loadline home holds %q after stop, want only the config", names)
		}
		if _, err := os.Stat(filepath.Join(home, "token")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("stop created the token (%v)", err)
		}
	}

	t.Run("nothing answers", func(t *testing.T) {
		home := stopHome(t)
		writeConfigPort(t, home, porttest.Free(t))

		if got := run(t, "stop"); got.code != 0 {
			t.Errorf("stop = %d, stderr %q; want 0", got.code, got.stderr)
		}
		assertNoToken(t, home)
	})

	t.Run("a server answers", func(t *testing.T) {
		home := stopHome(t)
		fake := servertest.Start(t, servertest.Ours(servertest.Token(2)))
		writeConfigPort(t, home, fake.Port)

		if got := run(t, "stop"); got.code != 1 || !strings.Contains(got.stderr, "another installation") {
			t.Errorf("stop = %d, stderr %q; want 1 and the server left to its installation", got.code, got.stderr)
		}
		assertNoToken(t, home)
		if !fake.Answers() {
			t.Error("the server stopped answering, want it left running")
		}
	})
}

// leaveRecord leaves holder's record in the lock's file at path with nobody
// holding the lock, as a server that crashed or was ended does, and returns
// what the file holds.
func leaveRecord(t *testing.T, path string, holder serverlock.Holder) string {
	t.Helper()
	record, err := json.Marshal(holder)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, record, 0o600); err != nil {
		t.Fatal(err)
	}
	return string(record)
}

// noAnswer is what stop says when nothing answers on port, but the record
// names pid, which runs, as the server there.
func noAnswer(port, pid int) string {
	return fmt.Sprintf("No Loadline server answers on port %d.\n"+
		"The data directory's record names process %d as the server there, which may be starting or stopping. "+
		"If that is a loadline process and still runs in a moment, end it, and a running session starts the next server.\n", port, pid)
}

// goneProcess returns the ID of a process that has exited.
func goneProcess(t *testing.T) int {
	t.Helper()
	process := exetest.Start(t)
	process.End()
	return process.PID()
}

// assertHomeHolds fails unless home holds a config and a lock's file that
// still says record, and nothing else.
func assertHomeHolds(t *testing.T, home, record string) {
	t.Helper()
	if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json", "server.lock"}) {
		t.Errorf("Loadline's home holds %q, want only the config and the lock's file that were there", names)
	}
	got, err := os.ReadFile(filepath.Join(home, "server.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != record {
		t.Errorf("the lock's file holds %q, want it left at %q", got, record)
	}
}

// A server on another port that holds the data directory is the one a user
// whose configured port is silent is after: no other can start while it
// runs. Stop names it, and what stops it, and does no more than read.
func TestRunStop_NamesTheServerThatHoldsTheDataDirectoryOnAnotherPort(t *testing.T) {
	names := func(port, elsewhere int) string {
		return fmt.Sprintf("No Loadline server is running on port %d.\n"+
			"The Loadline server on port %d holds the data directory; stop it with loadline stop --port %d.\n", port, elsewhere, elsewhere)
	}
	namesNone := func(port, _ int) string { return fmt.Sprintf("No Loadline server is running on port %d.\n", port) }
	namesProcess := func(port, _ int) string { return noAnswer(port, os.Getpid()) }
	for _, tc := range []struct {
		name   string
		holder func(t *testing.T, port, elsewhere int) serverlock.Holder
		want   func(port, elsewhere int) string
	}{
		{
			name: "started with serve --port",
			holder: func(_ *testing.T, _, elsewhere int) serverlock.Holder {
				return serverlock.Holder{Port: elsewhere, PID: os.Getpid(), PortGiven: true}
			},
			want: names,
		},
		{
			name: "from before a port change",
			holder: func(_ *testing.T, _, elsewhere int) serverlock.Holder {
				return serverlock.Holder{Port: elsewhere, PID: os.Getpid()}
			},
			want: names,
		},
		{
			// It runs, as far as can be told.
			name: "whose process cannot be watched",
			holder: func(t *testing.T, _, elsewhere int) serverlock.Holder {
				t.Helper()
				cli.CannotWatchProcesses(t)
				return serverlock.Holder{Port: elsewhere, PID: goneProcess(t)}
			},
			want: names,
		},
		{
			name: "whose process has exited",
			holder: func(t *testing.T, _, elsewhere int) serverlock.Holder {
				t.Helper()
				return serverlock.Holder{Port: elsewhere, PID: goneProcess(t), PortGiven: true}
			},
			want: namesNone,
		},
		{
			name: "on the port asked about",
			holder: func(_ *testing.T, port, _ int) serverlock.Holder {
				return serverlock.Holder{Port: port, PID: os.Getpid()}
			},
			want: namesProcess,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := stopHome(t)
			port, elsewhere := porttest.Free(t), porttest.Free(t)
			writeConfigPort(t, home, port)
			record := leaveRecord(t, filepath.Join(home, "server.lock"), tc.holder(t, port, elsewhere))

			got := run(t, "stop")

			if want := tc.want(port, elsewhere); got.code != 0 || got.stdout != want || got.stderr != "" {
				t.Errorf("stop = %d, stdout %q, stderr %q; want 0 and %q", got.code, got.stdout, got.stderr, want)
			}
			assertHomeHolds(t, home, record)
		})
	}
}

// A server from 0.1.0 has no stop route, and a server Windows detached gets
// no signal, so the instruction gives the line that ends it, and nothing
// else, wherever it was started from: 0.1.0's open and serve run the binary
// the user ran, not the one install put in bin. On Windows that is the
// process listening on the port, when its name is Loadline's; elsewhere
// every loadline serve of the user's, as the instruction says. Either line
// says what it did.
func TestOldServerInstruction(t *testing.T) {
	t.Run("windows", func(t *testing.T) {
		text := cli.OldServerInstruction("windows", 8289)

		for _, want := range []string{
			"End it once, in PowerShell:\n",
			"Get-NetTCPConnection -State Listen -LocalPort 8289 ",
			"Where-Object { $_.ProcessName -like 'loadline*' }",
			"| Stop-Process -PassThru",
			"'Nothing was ended: no Loadline server listens on port 8289.'",
			"Then start the new one:\n  loadline open\n",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("instruction %q lacks %q", text, want)
			}
		}
	})

	t.Run("unix", func(t *testing.T) {
		text := cli.OldServerInstruction("linux", 8289)

		for _, want := range []string{
			"port 8289", "this ends every loadline serve that runs as you",
			"and may also end another process of yours whose command line names loadline serve", "Nothing was ended", "loadline open",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("instruction %q lacks %q", text, want)
			}
		}
		// Run as root, pkill would end every user's server: the line keeps
		// to the processes of the user who runs it, as it says.
		m := regexp.MustCompile(`pkill -u "\$\(id -u\)" -f '([^']*)'`).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("instruction %q, want a pkill line kept to the user's own processes", text)
		}
		pattern, err := regexp.Compile(m[1])
		if err != nil {
			t.Fatalf("pattern %q does not compile: %v", m[1], err)
		}
		for _, folder := range []string{`plain`, `with space`, `O'Neil`, `[brackets]`, `c++`, `Ünïcödé 数据`, "back`tick"} {
			for _, command := range []string{
				"/home/" + folder + "/.local/state/loadline/bin/loadline serve",
				"/home/" + folder + "/Downloads/loadline_0.1.0/loadline serve --no-open",
			} {
				if !pattern.MatchString(command) {
					t.Errorf("pattern %q misses %s", m[1], command)
				}
			}
		}
		for _, command := range []string{"loadline serve --port 9000", "./loadline serve", "bin/loadline serve --no-open"} {
			if !pattern.MatchString(command) {
				t.Errorf("pattern %q misses %s, a loadline serve started from PATH or a folder", m[1], command)
			}
		}
		// pkill -f matches the whole command line, so a program that names a
		// loadline folder and serve among its arguments is no server, and is
		// left alone when it was run from PATH.
		for _, command := range []string{
			"/home/u/bin/loadline install", "/home/u/bin/loadline servers", "/home/u/bin/myloadline serve",
			"grep loadline serve", "make -C /home/u/src/loadline serve", "npm --prefix /home/u/src/loadline serve",
			"vim /home/u/notes/loadline serve", "sh -c /home/u/bin/loadline serve --no-open",
		} {
			if pattern.MatchString(command) {
				t.Errorf("pattern %q matches %s", m[1], command)
			}
		}
		// pkill sees no boundary between arguments, so one run by an absolute
		// path, as a script is through its shebang, that names .../loadline
		// serve later on is ended too, as the line says it may be.
		for _, command := range []string{"/usr/bin/vim notes/loadline serve", "/bin/sh /home/u/bin/start /home/u/bin/loadline serve"} {
			if !pattern.MatchString(command) {
				t.Errorf("pattern %q no longer matches %s: the line's warning needs another look", m[1], command)
			}
		}
	})
}

func TestRun_HelpListsStop(t *testing.T) {
	if got := run(t, "help"); !strings.Contains(got.stdout, "\n  stop ") {
		t.Errorf("usage %q does not list stop", got.stdout)
	}
}
