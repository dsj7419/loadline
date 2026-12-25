// Package forward carries envelopes from loadline hook and loadline tap to
// the server on the loopback interface, and keeps the hook events the server
// could not take in a spool until it can. Its client also calls the server's
// API for the commands that report on it or open its dashboard.
package forward

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/dsj7419/loadline/internal/protocol"
)

const (
	// HookPath is the server's ingest route for hook envelopes.
	HookPath = "/ingest/hook"
	// StatusPath is the server's ingest route for status-line envelopes.
	StatusPath = "/ingest/status"

	tokenHeader = "X-Loadline-Token" //nolint:gosec // G101: the name of the header, not a credential
	healthPath  = "/healthz"
	appName     = "loadline"

	// maxAnswer is as much of an answer as the client reads. The server's
	// answers to it are a few dozen bytes.
	maxAnswer = 4 << 10
	// defaultHealthTimeout bounds Healthy unless a Client sets its own. A
	// server on the loopback interface that is up answers in well under a
	// millisecond, and a hook or a tap cannot wait much longer.
	defaultHealthTimeout = 150 * time.Millisecond
)

// direct is the HTTP client used when a Client names none. It never goes
// through a proxy, so the token and the events stay on the loopback
// interface whatever HTTP_PROXY says, and it follows no redirect, which
// would carry the token to wherever it points.
var direct = &http.Client{
	Transport: &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{}).DialContext,
		MaxIdleConnsPerHost: 2,
		IdleConnTimeout:     30 * time.Second,
		DisableCompression:  true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Client posts envelopes to a Loadline server.
type Client struct {
	// BaseURL is the server's address, such as LoopbackURL(port).
	BaseURL string
	// Token is the ingest token. Healthy does not need it.
	Token []byte
	// HTTP sends the requests. Nil means a client that never uses a proxy
	// and follows no redirect.
	HTTP *http.Client
	// HealthTimeout bounds Healthy. Zero means 150 ms, which the hook and
	// tap hot path can afford; a caller off it may give a busy server longer.
	HealthTimeout time.Duration
}

// StatusError is the error of a Get or Post that the server answered with a
// status other than 200.
type StatusError struct {
	// Method is the request method, such as GET.
	Method string
	Path   string
	// Code is the status code, such as 401.
	Code int
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%s %s: the server answered %s", strings.ToLower(e.Method), e.Path, statusText(e.Code))
}

// statusText names a status by its code alone, in net/http's words for it,
// such as "401 Unauthorized", or by the number where it has none. The reason
// phrase of the status line is the answering process's own text, and the
// commands print a refusal: escape sequences there would act on the
// terminal.
func statusText(code int) string {
	if text := http.StatusText(code); text != "" {
		return strconv.Itoa(code) + " " + text
	}
	return strconv.Itoa(code)
}

// LoopbackURL returns the base URL of a server listening on port of the
// loopback interface.
func LoopbackURL(port int) string {
	return "http://127.0.0.1:" + strconv.Itoa(port)
}

// Send posts env to the ingest route at path and reports an error unless the
// server takes it with a 2xx answer. The context bounds the whole exchange.
func (c Client) Send(ctx context.Context, path string, env protocol.Envelope) error {
	body, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("encode envelope: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(tokenHeader, string(c.Token))

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("post envelope: %w", err)
	}
	defer closeAnswer(resp)
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("post envelope to %s: the server answered %s", path, statusText(resp.StatusCode))
	}
	return nil
}

// Get fetches path with the token and returns the answer, which must be a
// 200 of at most limit bytes; any other status is a *StatusError. The context
// bounds the whole exchange.
func (c Client) Get(ctx context.Context, path string, limit int64) ([]byte, error) {
	return c.call(ctx, http.MethodGet, path, limit)
}

// Post posts to path with the token and no body, and returns the answer,
// which must be a 200 of at most limit bytes. The context bounds the whole
// exchange.
func (c Client) Post(ctx context.Context, path string, limit int64) ([]byte, error) {
	return c.call(ctx, http.MethodPost, path, limit)
}

func (c Client) call(ctx context.Context, method, path string, limit int64) ([]byte, error) {
	request := strings.ToLower(method) + " " + path
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set(tokenHeader, string(c.Token))

	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", request, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, &StatusError{Method: method, Path: path, Code: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", request, err)
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s: the answer is over %d bytes", request, limit)
	}
	return body, nil
}

// Healthy reports whether a Loadline server answers at BaseURL. It gives up
// after HealthTimeout, or sooner when ctx ends, and anything but a 200 whose
// body, within its first 4 KiB, names the app counts as no.
func (c Client) Healthy(ctx context.Context) bool {
	_, ok := c.ServerVersion(ctx)
	return ok
}

// NoteAnswer returns a context for one call of a Client, and a function
// that reports whether anything has answered that call. A program that says
// anything at all has, though it may not speak HTTP; the call itself only
// tells that no Loadline server answered as it should.
func NoteAnswer(ctx context.Context) (noted context.Context, answered func() bool) {
	// The transport may still call the hook once the call has given up.
	var heard atomic.Bool
	noted = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotFirstResponseByte: func() { heard.Store(true) },
	})
	return noted, heard.Load
}

// ServerVersion returns the version the Loadline server at BaseURL names in
// its health answer, and whether one answers, as Healthy finds it.
func (c Client) ServerVersion(ctx context.Context) (string, bool) {
	info, ok := c.ServerInfo(ctx)
	return info.Version, ok
}

// Info is what a Loadline server's health answer says of it.
type Info struct {
	Version string
	// Demo says it serves a made-up machine, as loadline serve --demo does.
	Demo bool
}

// ServerInfo returns what the Loadline server at BaseURL says of itself in
// its health answer, and whether one answers, as Healthy finds it.
func (c Client) ServerInfo(ctx context.Context) (Info, bool) {
	ctx, cancel := context.WithTimeout(ctx, c.healthTimeout())
	defer cancel()
	return c.serverInfo(ctx)
}

// serverInfo is ServerInfo, bounded by ctx alone.
func (c Client) serverInfo(ctx context.Context) (Info, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+healthPath, http.NoBody)
	if err != nil {
		return Info{}, false
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return Info{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return Info{}, false
	}
	answer, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return Info{}, false
	}
	var health struct {
		App     string `json:"app"`
		Version string `json:"version"`
		Demo    bool   `json:"demo"`
	}
	if err := json.Unmarshal(answer, &health); err != nil || health.App != appName {
		return Info{}, false
	}
	return Info{Version: health.Version, Demo: health.Demo}, true
}

// versionForm is the form of a Loadline version, such as 0.1.1 or
// 0.2.0-rc.1+build.7.
var versionForm = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,64}$`)

// VersionForm reports whether version, as a health answer names it, has the
// form of a Loadline version. Whatever answers on a port names its own.
func VersionForm(version string) bool { return versionForm.MatchString(version) }

// ShownVersion is version as the commands name a server's to the user: as it
// is when it has the form of a version, and "another version" otherwise. Up
// to 4 KiB of the answering program's own text, words that read as
// Loadline's or sequences that act on the terminal, would otherwise reach
// the command's line.
func ShownVersion(version string) string {
	if VersionForm(version) {
		return version
	}
	return "another version"
}

// healthTimeout is how long a server is given to say how it is.
func (c Client) healthTimeout() time.Duration {
	if c.HealthTimeout <= 0 {
		return defaultHealthTimeout
	}
	return c.HealthTimeout
}

// PortAnswer is what came of asking a port for a Loadline server's health.
// With none of the four set, nothing has the port.
type PortAnswer struct {
	// Server is what a Loadline server says of itself.
	Server     Info
	IsLoadline bool
	// IsOther says that another program has the port.
	IsOther bool
	// IsSilent says that something has the port, but says nothing: another
	// program, or a server that starts or waits for the history.
	IsSilent bool
	// IsUnclear says that no connection came about in the time given, as on
	// a computer that stalls, so that something may have the port or not.
	IsUnclear bool
}

// NothingMet reports that no connection to the port came about, refused or
// not. Whether a server could start there, only trying the port then tells.
func (a PortAnswer) NothingMet() bool {
	return a == PortAnswer{} || a.IsUnclear
}

// AskPort asks what has the port at c's address. It is for a caller that is
// to put a server there, and so must tell another program from a server that
// waits for the history, which takes connections and leaves them be. It
// hears more than NoteAnswer: a program that hangs up is another one too. So
// is one that speaks before it is asked, whose words net/http drops together
// with the connection.
//
// A server that gives up its wait drops its connections as well, but then
// has no port any more. So a port that hung up is asked once more, and is
// another program's if it does so again.
func (c Client) AskPort(ctx context.Context) PortAnswer {
	answer, hungUp := c.askPortOnce(ctx)
	if hungUp {
		answer, hungUp = c.askPortOnce(ctx)
		answer.IsOther = answer.IsOther || hungUp
	}
	return answer
}

// askPortOnce is one ask of AskPort's. hungUp reports that something took
// the connection and let go of it with nothing heard.
func (c Client) askPortOnce(ctx context.Context) (answer PortAnswer, hungUp bool) {
	ctx, cancel := context.WithTimeout(ctx, c.healthTimeout())
	defer cancel()
	asking, answered := NoteAnswer(ctx)
	var connected atomic.Bool
	asking = httptrace.WithClientTrace(asking, &httptrace.ClientTrace{
		GotConn: func(httptrace.GotConnInfo) { connected.Store(true) },
	})
	// A second limit set in there could end the request before this one does,
	// and the timeout would read as a refusal or a hang-up.
	server, isLoadline := c.serverInfo(asking)
	switch {
	case isLoadline:
		return PortAnswer{Server: server, IsLoadline: true}, false
	case answered():
		return PortAnswer{IsOther: true}, false
	}
	gaveUp := ctx.Err() != nil
	return PortAnswer{IsSilent: connected.Load() && gaveUp, IsUnclear: !connected.Load() && gaveUp}, connected.Load() && !gaveUp
}

func (c Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return direct
}

// closeAnswer reads what is left of a short answer, so that its connection
// can carry the next request, and closes it.
func closeAnswer(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxAnswer))
	_ = resp.Body.Close()
}
