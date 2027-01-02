package server_test

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/server"
	"github.com/dsj7419/loadline/internal/web"
)

func demoDeps(d *server.Deps) { d.Demo = true }

// A demo server shows a made-up machine. Were it to take the real hooks'
// events it would show them as made up, and the hooks, finding them taken,
// would not keep them for the real server.
func TestDemo_RefusesEveryIngestRoute(t *testing.T) {
	routes := map[string]func() *http.Request{
		"hook":   func() *http.Request { return hookRequest(hookEnvelope(t, eventID(1))) },
		"status": func() *http.Request { return statusRequest(statusEnvelope(t, eventID(2))) },
		"logs":   func() *http.Request { return logsRequest(logsExport(apiRequestRecord("s1", "m", 1))) },
	}
	for name, route := range routes {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, demoDeps)

			rec := h.do(route())

			assertJSONError(t, rec, http.StatusServiceUnavailable)
			assertJSONBody(t, rec, `{"error":"demo mode"}`)
			h.assertNothingApplied(t)
			if at := h.srv.Feeds()[name]; !at.IsZero() {
				t.Errorf("%s feed noted at %v, want nothing received", name, at)
			}
		})
	}
}

// Install tells by it that the server it stopped was a demo, not the
// server the hooks start.
func TestHealthz_SaysWhenItIsADemo(t *testing.T) {
	h := newHarness(t, demoDeps)

	rec := h.do(request(http.MethodGet, "/healthz", nil))

	assertStatus(t, rec, http.StatusOK)
	assertJSONBody(t, rec, `{"app":"loadline","version":"1.2.3","demo":true}`)
}

// A page left open takes no view from a server of the other kind, which this
// event tells it before the first one.
func TestDemo_BeginsEveryStreamBySayingSo(t *testing.T) {
	h, ts := newStreamServer(t, nil, demoDeps)
	h.sink.setView(testView(t0))

	for range 2 {
		ev, err := dialStream(t, ts).next(t)
		if want := (sseEvent{name: "server", data: `{"version":"1.2.3","demo":true}`}); err != nil || ev != want {
			t.Errorf("first event = %+v, %v; want %+v", ev, err, want)
		}
	}
}

func TestDemo_IndexSaysSo(t *testing.T) {
	built, err := fs.ReadFile(web.FS(), "index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	const unsaid = `<meta name="loadline-demo" content="">`
	if n := strings.Count(string(built), unsaid); n != 1 {
		t.Fatalf("the built page holds %s %d times, want once:\n%s", unsaid, n, built)
	}
	const said = `<meta name="loadline-demo" content="true">`
	for _, demo := range []bool{false, true} {
		h := newHarness(t, func(d *server.Deps) { d.Static, d.Demo = web.FS(), demo })

		rec := h.do(request(http.MethodGet, "/", nil))

		assertStatus(t, rec, http.StatusOK)
		if got := strings.Contains(rec.Body.String(), said); got != demo {
			t.Errorf("with Demo %v, the page holds %s: %v\n%s", demo, said, got, rec.Body.String())
		}
	}
}

func TestDemo_IngestStillNeedsTheToken(t *testing.T) {
	h := newHarness(t, demoDeps)
	r := hookRequest(hookEnvelope(t, eventID(1)))
	r.Header.Del(tokenHeader)

	assertJSONError(t, h.do(r), http.StatusUnauthorized)
}

func TestDemo_ServesEverythingElse(t *testing.T) {
	h := newHarness(t, demoDeps)

	assertStatus(t, h.do(request(http.MethodGet, "/healthz", nil)), http.StatusOK)
	assertStatus(t, h.do(cookieRequest("/api/snapshot")), http.StatusOK)
	assertStatus(t, h.do(request(http.MethodGet, "/", nil)), http.StatusOK)
	assertStatus(t, h.do(tokenRequest(http.MethodGet, "/api/diag", nil)), http.StatusOK)
	assertStatus(t, h.do(tokenRequest(http.MethodPost, "/api/login-code", nil)), http.StatusOK)
	assertLoggedIn(t, login(h, h.srv.MintLoginCode()))
}
