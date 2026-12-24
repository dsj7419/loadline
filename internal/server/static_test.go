package server_test

import (
	"io/fs"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/dsj7419/loadline/internal/server"
	"github.com/dsj7419/loadline/internal/web"
)

func TestStatic_ServesTheUI(t *testing.T) {
	tests := []struct {
		target   string
		wantBody string
		wantType string
	}{
		{target: "/", wantBody: "<!doctype html><title>Loadline</title>", wantType: "text/html"},
		{target: "/app.js", wantBody: "console.log('loadline')"},
		{target: "/assets/app.css", wantBody: "body{margin:0}"},
		{target: "/docs/", wantBody: "<p>docs</p>", wantType: "text/html"},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			h := newHarness(t)

			rec := h.do(request(http.MethodGet, tt.target, nil))

			assertStatus(t, rec, http.StatusOK)
			if got := rec.Body.String(); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, tt.wantType) {
				t.Errorf("Content-Type = %q, want %s", ct, tt.wantType)
			}
		})
	}
}

func TestStatic_RedirectsLikeAFileServer(t *testing.T) {
	tests := []struct{ target, location string }{
		{target: "/index.html", location: "./"},
		{target: "/docs", location: "docs/"},
		{target: "/app.js/", location: "../app.js"},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			h := newHarness(t)

			rec := h.do(request(http.MethodGet, tt.target, nil))

			assertStatus(t, rec, http.StatusMovedPermanently)
			if got := rec.Header().Get("Location"); got != tt.location {
				t.Errorf("Location = %q, want %q", got, tt.location)
			}
		})
	}
}

func TestStatic_ListsNoDirectoriesAndKnowsNoOtherPaths(t *testing.T) {
	for _, target := range []string{
		"/assets/",
		"/assets",
		"/odd/",
		"/missing.js",
		"/docs/missing.html",
		"/api/unknown",
		"/ingest/hook",
		"/v1/logs",
	} {
		t.Run(target, func(t *testing.T) {
			h := newHarness(t)

			rec := h.do(request(http.MethodGet, target, nil))

			assertJSONError(t, rec, http.StatusNotFound)
			if strings.Contains(rec.Body.String(), "app.css") {
				t.Errorf("body %q lists a directory", rec.Body.String())
			}
		})
	}
}

func TestStatic_NoFilesServesNothing(t *testing.T) {
	h := newHarness(t, func(d *server.Deps) { d.Static = nil })

	assertJSONError(t, h.do(request(http.MethodGet, "/", nil)), http.StatusNotFound)
	assertStatus(t, h.do(request(http.MethodGet, "/healthz", nil)), http.StatusOK)
}

// The page sends X-Content-Type-Options: nosniff, so a browser runs a script
// or applies a stylesheet only under its exact type. The types are the
// server's own rather than the operating system's, which on Windows come
// from the registry and can be anything.
func TestStatic_TypesEachEmbeddedFileItself(t *testing.T) {
	files := fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html>")},
		"app.js":            {Data: []byte("start()")},
		"app.css":           {Data: []byte("body{}")},
		"fonts/inter.woff2": {Data: []byte("wOF2")},
		"fonts/LICENSE.txt": {Data: []byte("OFL")},
		"img/mark.png":      {Data: []byte{0x89, 'P', 'N', 'G'}},
		"img/mark.svg":      {Data: []byte("<svg/>")},
		"docs/index.html":   {Data: []byte("<p>docs</p>")},
		"upper/APP.JS":      {Data: []byte("start()")},
		"other/data.bin":    {Data: []byte{0, 1}},
	}
	tests := []struct{ target, want string }{
		{target: "/", want: "text/html; charset=utf-8"},
		{target: "/docs/", want: "text/html; charset=utf-8"},
		{target: "/app.js", want: "text/javascript; charset=utf-8"},
		{target: "/upper/APP.JS", want: "text/javascript; charset=utf-8"},
		{target: "/app.css", want: "text/css; charset=utf-8"},
		{target: "/fonts/inter.woff2", want: "font/woff2"},
		{target: "/fonts/LICENSE.txt", want: "text/plain; charset=utf-8"},
		{target: "/img/mark.png", want: "image/png"},
		{target: "/img/mark.svg", want: "image/svg+xml"},
	}
	for _, tt := range tests {
		t.Run(tt.target, func(t *testing.T) {
			h := newHarness(t, func(d *server.Deps) { d.Static = files })

			rec := h.do(request(http.MethodGet, tt.target, nil))

			assertStatus(t, rec, http.StatusOK)
			if got := rec.Header().Get("Content-Type"); got != tt.want {
				t.Errorf("Content-Type = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestStatic_TypesNoRedirectOrMissingFile(t *testing.T) {
	files := fstest.MapFS{"app.js": {Data: []byte("start()")}, "index.html": {Data: []byte("<!doctype html>")}}
	for _, target := range []string{"/app.js/", "/index.html"} {
		t.Run(target, func(t *testing.T) {
			h := newHarness(t, func(d *server.Deps) { d.Static = files })

			rec := h.do(request(http.MethodGet, target, nil))

			assertStatus(t, rec, http.StatusMovedPermanently)
			if got := rec.Header().Get("Content-Type"); strings.HasPrefix(got, "text/javascript") {
				t.Errorf("a redirect carries the script type %q", got)
			}
		})
	}
}

// The built page leaves room for the version of the server that serves it,
// which it compares with the version of each server it connects to. The
// version is the build's, and is escaped like any text put into HTML.
func TestStatic_IndexNamesTheServersVersion(t *testing.T) {
	tests := []struct{ name, version, want string }{
		{name: "a release", version: "0.2.0", want: "0.2.0"},
		{name: "a build between releases", version: "v0.2.0-3-gabc1234-dirty", want: "v0.2.0-3-gabc1234-dirty"},
		{name: "markup", version: `"><script src='/x.js'></script>&`, want: "&#34;&gt;&lt;script src=&#39;/x.js&#39;&gt;&lt;/script&gt;&amp;"},
		{name: "none", version: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness(t, func(d *server.Deps) { d.Static, d.Version = web.FS(), tt.version })

			rec := h.do(request(http.MethodGet, "/", nil))

			assertStatus(t, rec, http.StatusOK)
			built, err := fs.ReadFile(web.FS(), "index.html")
			if err != nil {
				t.Fatalf("read index.html: %v", err)
			}
			const element = `<meta name="loadline-version" content="`
			if n := strings.Count(string(built), element+`">`); n != 1 {
				t.Fatalf("the built page holds the empty version element %d times, want once:\n%s", n, built)
			}
			if want := strings.Replace(string(built), element, element+tt.want, 1); rec.Body.String() != want {
				t.Errorf("GET / =\n%s\nwant the built page with its version filled in:\n%s", rec.Body.String(), want)
			}
			if got := rec.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
				t.Errorf("Content-Type = %q, want text/html; charset=utf-8", got)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != contentSecurityPolicy {
				t.Errorf("Content-Security-Policy = %q, want %q", got, contentSecurityPolicy)
			}
		})
	}
}

// A reload after an upgrade has to bring the new page. The files keep their
// names from version to version, so a browser that kept app.js would run the
// old script in a page that names the new version.
func TestStatic_AReloadFetchesThePageAnew(t *testing.T) {
	for _, target := range []string{"/", "/app.js", "/app.css"} {
		t.Run(target, func(t *testing.T) {
			h := newHarness(t, func(d *server.Deps) { d.Static = web.FS() })
			r := request(http.MethodGet, target, nil)
			// What a browser that kept a copy asks with.
			r.Header.Set("If-Modified-Since", "Tue, 24 Nov 2026 12:00:00 GMT")
			r.Header.Set("If-None-Match", `"kept"`)

			rec := h.do(r)

			assertStatus(t, rec, http.StatusOK)
			if rec.Body.Len() == 0 {
				t.Error("the answer is empty, want the file")
			}
			if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
				t.Errorf("Cache-Control = %q, want no-cache", got)
			}
		})
	}
}
