package serverctl_test

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
)

// Start is through as soon as a server answers, whichever that is.
func TestStart_ReturnsWhatAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		began := time.Now()
		server := &scripted{t: t, answer: func(*http.Request) (*http.Response, error) {
			if time.Since(began) < time.Second {
				return nil, errors.New("connection refused")
			}
			return answerOK(`{"app":"loadline","version":"0.2.0","demo":true}`), nil
		}}
		var spawned []string
		spawn := func(exe string, args ...string) error {
			spawned = append([]string{exe}, args...)
			return nil
		}

		got, err := serverctl.Start(t.Context(), server.client(), serverctl.StartOptions{Exe: "bin/loadline", Spawn: spawn, Wait: time.Minute})

		if want := (serverclient.Info{Version: "0.2.0", Demo: true}); got != want || err != nil {
			t.Errorf("Start = %+v, %v; want %+v", got, err, want)
		}
		if waited := time.Since(began); waited != time.Second {
			t.Errorf("Start took %v, want the second until a server answered", waited)
		}
		if want := []string{"bin/loadline", "serve", "--no-open"}; !slices.Equal(spawned, want) {
			t.Errorf("Start ran %q, want %q", spawned, want)
		}
	})
}

func TestStart_TellsWhyNoServerAnswers(t *testing.T) {
	noFile := errors.New("no such file")
	for name, tt := range map[string]struct {
		spawn  error
		bound  time.Duration
		want   error
		waited time.Duration
	}{
		"the server does not start":  {spawn: noFile, bound: time.Hour, want: noFile},
		"the server does not answer": {bound: time.Hour, want: serverctl.ErrNoAnswer, waited: time.Minute},
		"the context ends first":     {bound: time.Second, want: context.DeadlineExceeded, waited: time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tt.bound)
				defer cancel()
				server := &scripted{t: t, answer: func(*http.Request) (*http.Response, error) { return nil, errors.New("connection refused") }}
				spawn := func(string, ...string) error { return tt.spawn }
				began := time.Now()

				got, err := serverctl.Start(ctx, server.client(), serverctl.StartOptions{Spawn: spawn, Wait: time.Minute})

				if got != (serverclient.Info{}) || !errors.Is(err, tt.want) {
					t.Errorf("Start = %+v, %v; want nothing and %v", got, err, tt.want)
				}
				if waited := time.Since(began); waited != tt.waited {
					t.Errorf("Start took %v, want %v", waited, tt.waited)
				}
			})
		})
	}
}

// A server that takes each request but answers none does not hold Start up
// past the wait: the last question ends with it.
func TestStart_AsksNoLongerThanItsWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := &scripted{t: t, answer: func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}}
		spawn := func(string, ...string) error { return nil }
		began := time.Now()

		_, err := serverctl.Start(t.Context(), server.client(), serverctl.StartOptions{Spawn: spawn, Wait: time.Minute})

		if waited := time.Since(began); !errors.Is(err, serverctl.ErrNoAnswer) || waited != time.Minute {
			t.Errorf("Start = %v after %v, want ErrNoAnswer after 1m", err, waited)
		}
	})
}
