// Package wire names what Loadline's server and its clients must agree on:
// the paths the server answers, the header that carries the ingest token, the
// form of a login code, and the loopback address with all that follows from it.
// The server's routes and its check of a request's host and origin go by it,
// and so does whatever calls the server or writes its address into Claude
// Code's settings.
//
// These are not free to change. The settings of an installed Loadline name
// the address, the path of the logs and the header, and a hook, a status line
// or an install of one version calls a server of another.
package wire

import (
	"encoding/hex"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// The paths of the ingest routes, which take events.
const (
	// HookPath takes hook envelopes.
	HookPath = "/ingest/hook"
	// StatusPath takes status-line envelopes.
	StatusPath = "/ingest/status"
	// LogsPath takes the log events of Claude Code's OpenTelemetry exporter,
	// whose settings name it.
	LogsPath = "/v1/logs"
)

// The paths of the routes that tell of the server and its state, sign a
// browser in, and stop the server.
const (
	// HealthPath tells that a Loadline server answers, and its version.
	HealthPath = "/healthz"
	// SnapshotPath gives the view of the accounts and sessions. The
	// dashboard's page names it in its own code too.
	SnapshotPath = "/api/snapshot"
	// EventsPath streams that view as it changes. No Go client reads it: the
	// dashboard's page does, and names the same path in its own code.
	EventsPath = "/api/events"
	// DiagPath gives the server's diagnostics.
	DiagPath = "/api/diag"
	// LoginCodePath mints a login code.
	LoginCodePath = "/api/login-code"
	// LoginPath trades a login code, in the query's code, for the dashboard's
	// cookie. A browser opens it.
	LoginPath = "/login"
	// StopPath has the server stop.
	StopPath = "/api/stop"
)

// TokenHeader is the header that carries the ingest token.
const TokenHeader = "X-Loadline-Token" //nolint:gosec // G101: the name of the header, not a credential

const (
	scheme = "http://"
	// loopback is written as a number, since a name resolves as the hosts
	// file says.
	loopback = "127.0.0.1"
	// loopbackName is the name a browser may be given in place of loopback.
	loopbackName = "localhost"
)

// LoginCodeBytes is how many random bytes a login code is made of. The code is
// those in lower-case hex, which a URL holds as they are.
const LoginCodeBytes = 16

// IsLoginCode reports whether code has the form that the server mints its
// login codes in.
func IsLoginCode(code string) bool {
	if len(code) != hex.EncodedLen(LoginCodeBytes) {
		return false
	}
	for _, c := range []byte(code) {
		digit, letter := '0' <= c && c <= '9', 'a' <= c && c <= 'f'
		if !digit && !letter {
			return false
		}
	}
	return true
}

// OTLPHeaderPrefix is what stands before the token where the OpenTelemetry
// exporter's settings list the headers it sends: the name of TokenHeader, in
// lower case, and an equals sign.
func OTLPHeaderPrefix() string { return strings.ToLower(TokenHeader) + "=" }

// ListenAddress is where the server listens: port of the IPv4 loopback
// address.
func ListenAddress(port int) string { return hostPort(loopback, port) }

// BaseURL is the URL of the server on port, to which a client adds a path.
func BaseURL(port int) string { return scheme + ListenAddress(port) }

// LoginURL is what a browser opens to sign in, with code, to the dashboard of
// the server on port.
func LoginURL(port int, code string) string {
	return BaseURL(port) + LoginPath + "?code=" + url.QueryEscape(code)
}

// AllowedHosts are the only Host headers that the server on port lets
// through: its address, which every client sends, and the loopback name.
func AllowedHosts(port int) []string {
	return []string{ListenAddress(port), hostPort(loopbackName, port)}
}

// AllowedOrigins are the only Origin headers that the server on port lets
// through on a request that changes something: those of a page it served
// itself, under any of AllowedHosts.
func AllowedOrigins(port int) []string {
	hosts := AllowedHosts(port)
	origins := make([]string, len(hosts))
	for i, host := range hosts {
		origins[i] = scheme + host
	}
	return origins
}

func hostPort(host string, port int) string { return net.JoinHostPort(host, strconv.Itoa(port)) }
