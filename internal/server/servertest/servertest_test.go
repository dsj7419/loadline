package servertest_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"go.uber.org/goleak"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/server"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/wire"
)

func TestMain(m *testing.M) {
	exetest.Hold()
	goleak.VerifyTestMain(m)
}

const version = "1.2.3"

// said is an answer. The process that a stop answer names is left out of body,
// as the server and the stand-in have one each: ownProcess says that it was
// the one asked for.
type said struct {
	status      int
	contentType string
	body        map[string]any
	ownProcess  bool
}

func TestServer_AnswersAsTheServerItStandsInFor(t *testing.T) {
	token := servertest.Token(1)
	for name, tt := range map[string]struct {
		method, path string
		token        []byte
		demo         bool
	}{
		"health":                            {method: http.MethodGet, path: wire.HealthPath},
		"a demo's health":                   {method: http.MethodGet, path: wire.HealthPath, demo: true},
		"diagnostics":                       {method: http.MethodGet, path: wire.DiagPath, token: token},
		"diagnostics without a token":       {method: http.MethodGet, path: wire.DiagPath},
		"diagnostics with another's token":  {method: http.MethodGet, path: wire.DiagPath, token: servertest.Token(2)},
		"a stop request":                    {method: http.MethodPost, path: wire.StopPath, token: token},
		"a stop request without a token":    {method: http.MethodPost, path: wire.StopPath},
		"a stop request of another's token": {method: http.MethodPost, path: wire.StopPath, token: servertest.Token(2)},
	} {
		t.Run(name, func(t *testing.T) {
			standIn := servertest.Start(t, servertest.Ours(token), func(s *servertest.Server) { s.Version, s.Demo = version, tt.demo })
			ask := func(port, pid int) said {
				t.Helper()
				return ask(t, tt.method, wire.BaseURL(port)+tt.path, tt.token, pid)
			}

			got, want := ask(standIn.Port, standIn.Process.PID()), ask(realServer(t, token, tt.demo), os.Getpid())

			if !reflect.DeepEqual(got, want) {
				t.Errorf("the stand-in answered\n%+v\nwant, as the server does,\n%+v", got, want)
			}
		})
	}
}

// realServer has the server's own handler answer, and returns its port.
func realServer(t *testing.T, token []byte, demo bool) int {
	t.Helper()
	s := httptest.NewUnstartedServer(nil)
	port := hermetictest.PortOf(t, s.Listener.Addr())
	s.Config.Handler = server.New(server.Deps{Token: token, Port: port, Version: version, Demo: demo, Stop: func() {}}).Handler()
	s.Start()
	t.Cleanup(s.Close)
	return port
}

// ask returns the answer to a request with token to the server whose process is
// pid.
func ask(t *testing.T, method, url string, token []byte, pid int) said {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), method, url, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	request.Close = true
	if token != nil {
		request.Header.Set(wire.TokenHeader, string(token))
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	answer := said{status: response.StatusCode, contentType: response.Header.Get("Content-Type")}
	if err := json.Unmarshal(data, &answer.body); err != nil {
		t.Fatalf("%s %s answered %q: %v", method, url, data, err)
	}
	if named, ok := answer.body["pid"]; ok {
		answer.ownProcess = named == float64(pid)
		delete(answer.body, "pid")
	}
	return answer
}
