package serverctl_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/procwatch"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/wire"
)

// stopKindNames name what can come of asking a server to stop.
var stopKindNames = map[serverctl.Kind]string{
	serverctl.NoServer:     "no server",
	serverctl.Stopped:      "stopped",
	serverctl.CannotAsk:    "cannot ask",
	serverctl.NotOurs:      "not ours",
	serverctl.StillRunning: "still running",
	serverctl.Unwatched:    "unwatched",
	serverctl.Failed:       "failed",
}

// stopServer is serverctl.Stop. It returns what came of it by name, with why
// it failed.
func stopServer(ctx context.Context, client serverclient.Client, o serverctl.StopOptions) (string, error) {
	outcome := serverctl.Stop(ctx, client, o)
	return stopKindNames[outcome.Kind], outcome.Err
}

// cannotWatch watches no process, as Windows refuses to let some be.
func cannotWatch(pid int) (*procwatch.Process, error) {
	return nil, fmt.Errorf("open process %d: %w", pid, procwatch.ErrCannotWatch)
}

func TestStopServer_Outcomes(t *testing.T) {
	token := servertest.Token(1)
	ask := func(t *testing.T, client serverclient.Client) (string, error) {
		t.Helper()
		return stopServer(t.Context(), client, serverctl.StopOptions{Wait: hangBound})
	}

	t.Run("nothing answers", func(t *testing.T) {
		client := serverclient.Client{BaseURL: wire.BaseURL(porttest.Free(t)), Token: token, HealthTimeout: hangBound}
		if got, err := ask(t, client); got != "no server" || err != nil {
			t.Errorf("StopServer = %s, %v; want no server", got, err)
		}
	})

	t.Run("a server that stops", func(t *testing.T) {
		fake := servertest.Start(t, servertest.Ours(token))

		got, err := ask(t, fake.Client(token))

		if got != "stopped" || err != nil {
			t.Errorf("StopServer = %s, %v; want stopped", got, err)
		}
		if fake.Answers() {
			t.Error("StopServer said stopped while the server still answers")
		}
	})

	for _, status := range []int{http.StatusMethodNotAllowed, http.StatusNotFound} {
		t.Run(fmt.Sprintf("a server without the route, %d", status), func(t *testing.T) {
			fake := servertest.Start(t, servertest.Ours(token), servertest.Earlier(status))

			if got, err := ask(t, fake.Client(token)); got != "cannot ask" || err != nil {
				t.Errorf("StopServer = %s, %v; want cannot ask", got, err)
			}
			if !fake.Answers() {
				t.Error("the server stopped answering, want it left running")
			}
		})
	}

	t.Run("another installation's server", func(t *testing.T) {
		fake := servertest.Start(t, servertest.Ours(servertest.Token(2)))

		if got, err := ask(t, fake.Client(token)); got != "not ours" || err != nil {
			t.Errorf("StopServer = %s, %v; want not ours", got, err)
		}
		if !fake.Answers() {
			t.Error("the server stopped answering, want it left running")
		}
	})

	for name, edit := range map[string]func(*servertest.Server){
		"an answer that names no process": func(f *servertest.Server) { f.Answer, f.Lingers = `{"stopping":true}`, true },
		"an answer that is no JSON":       func(f *servertest.Server) { f.Answer, f.Lingers = `stopping`, true },
		"a server error":                  func(f *servertest.Server) { f.Refuse = http.StatusInternalServerError },
	} {
		t.Run(name, func(t *testing.T) {
			fake := servertest.Start(t, servertest.Ours(token), edit)

			if got, err := ask(t, fake.Client(token)); got != "failed" || err == nil {
				t.Errorf("StopServer = %s, %v; want failed, with why", got, err)
			}
		})
	}

	// The server stops answering well before its process exits, which is
	// what frees its binary and the history: stopped means both.
	t.Run("a server whose process lives on", func(t *testing.T) {
		fake := servertest.Start(t, servertest.Ours(token), func(f *servertest.Server) { f.KeepsProcess = true })
		clock := clocktest.New(t0)
		done := make(chan string, 1)
		go func() {
			got, _ := stopServer(context.Background(), fake.Client(token), serverctl.StopOptions{Wait: time.Minute, After: clock.AfterFunc})
			done <- got
		}()

		for range 3 {
			waitPollArmed(t, clock)
			select {
			case got := <-done:
				t.Fatalf("StopServer = %s while the process still runs, want it waiting", got)
			default:
			}
			clock.Advance(serverctl.PollEvery)
		}
		waitPollArmed(t, clock)
		// The fake closes its listener on a goroutine of its own, which the
		// clock does not wait for.
		waitFor(t, "the fake to stop answering, with only its process left", func() bool { return !fake.Answers() })
		fake.Process.End()
		clock.Advance(serverctl.PollEvery)

		if got := receiveWithin(t, done); got != "stopped" {
			t.Errorf("StopServer once the process exited = %s, want stopped", got)
		}
	})

	t.Run("a server whose process outlives the wait", func(t *testing.T) {
		fake := servertest.Start(t, servertest.Ours(token), func(f *servertest.Server) { f.KeepsProcess = true })
		clock := clocktest.New(t0)
		done := make(chan string, 1)
		go func() {
			got, _ := stopServer(context.Background(), fake.Client(token), serverctl.StopOptions{Wait: time.Minute, After: clock.AfterFunc})
			done <- got
		}()

		waitPollArmed(t, clock)
		clock.Advance(time.Minute)

		if got := receiveWithin(t, done); got != "still running" {
			t.Errorf("StopServer = %s, want still running", got)
		}
	})

	// Windows may refuse to let the process be watched. Once the server is
	// silent there is nothing more to wait for, and that is said as it is.
	t.Run("a server whose process cannot be watched", func(t *testing.T) {
		fake := servertest.Start(t, servertest.Ours(token), func(f *servertest.Server) { f.KeepsProcess = true })

		if got, err := stopServer(t.Context(), fake.Client(token), serverctl.StopOptions{Wait: hangBound, Watch: cannotWatch}); got != "unwatched" || err != nil {
			t.Errorf("StopServer = %s, %v; want unwatched", got, err)
		}
	})

	// Once the process the answer named has exited, the server is gone, its
	// history closed and its lock let go of: what answers on the port is
	// another server, as one a status line starts the moment the port is
	// free.
	t.Run("a port that answers on though the server's process exited", func(t *testing.T) {
		gone := exetest.Start(t)
		gone.End()
		fake := servertest.Start(t, servertest.Ours(token), func(f *servertest.Server) { f.Process, f.Lingers = gone, true })

		if got, err := ask(t, fake.Client(token)); got != "stopped" || err != nil {
			t.Errorf("StopServer = %s, %v; want stopped", got, err)
		}
	})

	// The next server has the port before the asked one is ever seen
	// silent. It is not asked to stop in its turn.
	t.Run("the next server has the port at once", func(t *testing.T) {
		fake := servertest.Start(t, servertest.Ours(token), func(f *servertest.Server) { f.Successor = "0.1.1-next" })

		if got, err := ask(t, fake.Client(token)); got != "stopped" || err != nil {
			t.Errorf("StopServer = %s, %v; want stopped", got, err)
		}
		if n := fake.StopsAsked(); n != 1 {
			t.Errorf("%d stop requests reached the port, want the one: the next server was asked to stop too", n)
		}
	})

	// A process that cannot be watched is gone, as far as can be told, only
	// once nothing answers.
	t.Run("a server whose process cannot be watched answers past the wait", func(t *testing.T) {
		fake := servertest.Start(t, servertest.Ours(token), func(f *servertest.Server) { f.Lingers = true })
		clock := clocktest.New(t0)
		done := make(chan string, 1)
		go func() {
			got, _ := stopServer(context.Background(), fake.Client(token), serverctl.StopOptions{Wait: time.Minute, After: clock.AfterFunc, Watch: cannotWatch})
			done <- got
		}()

		waitPollArmed(t, clock)
		clock.Advance(time.Minute)

		if got := receiveWithin(t, done); got != "still running" {
			t.Errorf("StopServer = %s, want still running", got)
		}
	})
}

// waitPollArmed waits until the wait for the next check of a stopping
// server is pending on clock, with all of it still to run.
func waitPollArmed(t *testing.T, clock *clocktest.Clock) {
	t.Helper()
	waitFor(t, "the next check of the server", func() bool { return slices.Contains(clock.JustArmed(), serverctl.PollEvery) })
}

// Besides what came of it, Stop tells which process it waited for and whether
// the server still answered, and it waits no longer than it was given. The
// server here says that this test's own process is stopping, which runs on.
func TestStop_TellsWhatOutlastedTheWait(t *testing.T) {
	const (
		health = "GET /healthz"
		stop   = "POST /api/stop"
	)
	pid := os.Getpid()
	noHandles := errors.New("no handles left")
	for name, tt := range map[string]struct {
		// silent has the server answer nothing once it is asked to stop.
		silent bool
		watch  procwatch.WatchFunc
		want   serverctl.Outcome
		waited time.Duration
		// asked, when set, is every request the server gets.
		asked []string
	}{
		"a server that answers on": {want: serverctl.Outcome{Kind: serverctl.StillRunning, PID: pid, Answering: true}, waited: time.Minute},
		// Silent once, it is not asked again: another server may have the port.
		"a silent server whose process runs on": {
			silent: true, want: serverctl.Outcome{Kind: serverctl.StillRunning, PID: pid}, waited: time.Minute, asked: []string{health, stop, health},
		},
		"a silent server that cannot be watched": {
			silent: true, watch: cannotWatch, want: serverctl.Outcome{Kind: serverctl.Unwatched, PID: pid}, asked: []string{health, stop, health},
		},
		"a server that watching fails for": {
			watch: func(int) (*procwatch.Process, error) { return nil, noHandles },
			want:  serverctl.Outcome{Kind: serverctl.Failed, PID: pid, Err: noHandles}, asked: []string{health, stop},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := &scripted{t: t}
				server.answer = func(r *http.Request) (*http.Response, error) {
					switch {
					case r.URL.Path == "/api/stop":
						return answerOK(fmt.Sprintf(`{"stopping":true,"pid":%d}`, pid)), nil
					case tt.silent && slices.Contains(server.asked, stop):
						return nil, errors.New("connection refused")
					}
					return answerOK(healthy), nil
				}
				began := time.Now()

				got := serverctl.Stop(t.Context(), server.client(), serverctl.StopOptions{Wait: time.Minute, Watch: tt.watch})

				if waited := time.Since(began); waited != tt.waited {
					t.Errorf("Stop took %v, want %v", waited, tt.waited)
				}
				if !errors.Is(got.Err, tt.want.Err) {
					t.Errorf("Stop failed with %v, want %v", got.Err, tt.want.Err)
				}
				got.Err, tt.want.Err = nil, nil
				if got != tt.want {
					t.Errorf("Stop = %+v, want %+v", got, tt.want)
				}
				if tt.asked != nil && !slices.Equal(server.asked, tt.asked) {
					t.Errorf("the server was asked %q, want %q", server.asked, tt.asked)
				}
			})
		})
	}
}

func TestStop_FailsWhenItsContextEndsWhileItWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		server := &scripted{t: t, answer: func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/stop" {
				return answerOK(fmt.Sprintf(`{"stopping":true,"pid":%d}`, os.Getpid())), nil
			}
			return answerOK(healthy), nil
		}}

		got := serverctl.Stop(ctx, server.client(), serverctl.StopOptions{Wait: time.Minute})

		if got.Kind != serverctl.Failed || got.PID != os.Getpid() || !errors.Is(got.Err, context.DeadlineExceeded) {
			t.Errorf("Stop = %+v, want it failed for its context, naming the process", got)
		}
	})
}

// A server that takes the request but never answers it holds neither question
// up for more than 5 s.
func TestStop_GivesUpOnARequestAfterFiveSeconds(t *testing.T) {
	for name, ask := range map[string]func(ctx context.Context, client serverclient.Client) bool{
		"asking it to stop": func(ctx context.Context, client serverclient.Client) bool {
			return serverctl.Stop(ctx, client, serverctl.StopOptions{Wait: time.Minute}).Kind == serverctl.Failed
		},
		"asking what it makes of the token": func(ctx context.Context, client serverclient.Client) bool {
			return serverctl.AskToken(ctx, client) != serverctl.TokenRefused
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := &scripted{t: t, answer: func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/healthz" {
						return answerOK(healthy), nil
					}
					<-r.Context().Done()
					return nil, r.Context().Err()
				}}
				began := time.Now()

				gaveUp := ask(t.Context(), server.client())

				if waited := time.Since(began); !gaveUp || waited != 5*time.Second {
					t.Errorf("gave up: %v, after %v; want it to after 5s", gaveUp, waited)
				}
			})
		})
	}
}

func TestAskToken_AsksWithoutStoppingTheServer(t *testing.T) {
	token := servertest.Token(1)
	for name, tt := range map[string]struct {
		edit func(*servertest.Server)
		want serverctl.TokenAnswer
	}{
		"this installation's server":        {edit: servertest.Ours(token), want: serverctl.TokenTaken},
		"another installation's server":     {edit: servertest.Ours(servertest.Token(2)), want: serverctl.TokenRefused},
		"a server that fails the request":   {edit: func(f *servertest.Server) { f.Diagnostics = http.StatusInternalServerError }},
		"a server that forbids the request": {edit: func(f *servertest.Server) { f.Diagnostics = http.StatusForbidden }},
	} {
		t.Run(name, func(t *testing.T) {
			fake := servertest.Start(t, tt.edit)

			if got := serverctl.AskToken(t.Context(), fake.Client(token)); got != tt.want {
				t.Errorf("AskToken = %v, want %v", got, tt.want)
			}
			if n := fake.StopsAsked(); n != 0 || !fake.Answers() {
				t.Errorf("the server was asked to stop %d times, or no longer answers; want it left alone", n)
			}
		})
	}
}
