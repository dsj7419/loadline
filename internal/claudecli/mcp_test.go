package claudecli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/outputtest"
)

// secret is in everything that must not come out.
const secret = "s3cret"

// harborServer is an MCP server with a secret in each place that can have one.
const harborServer = `{"type":"http","url":"https://mcp.example.com/?key=s3cret-query","headers":{"Authorization":"Bearer s3cret-header"},` +
	`"headersHelper":"harbor-headers s3cret-helper","command":"harbor-mcp","args":["--token","s3cret-argument"],"env":{"HARBOR_TOKEN":"s3cret-env"}}`

// inputCall is one run of claude that a fakeInput was asked for.
type inputCall struct {
	dir   domain.ConfigDir
	input string
	args  []string
}

// fakeInput is an InputRunner that notes each call, and answers as answer does.
type fakeInput struct {
	calls  []inputCall
	answer func(ctx context.Context) error
}

func (f *fakeInput) RunWithInput(ctx context.Context, dir domain.ConfigDir, input []byte, args ...string) ([]byte, error) {
	f.calls = append(f.calls, inputCall{dir: dir, input: string(input), args: args})
	if f.answer == nil {
		return []byte("Added " + string(input)), nil
	}
	return []byte(string(input)), f.answer(ctx)
}

// exited is the error of a claude that exited with a code.
type exited int

func (e exited) Error() string { return "exit status " + strconv.Itoa(int(e)) + ": " + secret }
func (e exited) ExitCode() int { return int(e) }

// wantFailure checks that err is the MCPAddError with this text, failure and
// code, and that no way to look at it shows more.
func wantFailure(t *testing.T, err error, text string, failure MCPAddFailure, code int) {
	t.Helper()
	failed, ok := errors.AsType[*MCPAddError](err)
	if !ok {
		t.Fatalf("the error is %T, %v; want an *MCPAddError", err, err)
	}
	if err.Error() != text || failed.Failure != failure || failed.Code != code {
		t.Errorf("the error is %q with failure %d and code %d;\nwant %q with %d and %d", err, failed.Failure, failed.Code, text, failure, code)
	}
	if inner := errors.Unwrap(err); inner != nil {
		t.Errorf("the error wraps %v; want nothing", inner)
	}
	encoded, jsonErr := json.Marshal(failed)
	shown := fmt.Sprintf("%v %+v %#v %q %s %x", err, err, err, err, encoded, *failed)
	if jsonErr != nil || strings.Contains(shown, secret) || strings.Contains(shown, fmt.Sprintf("%x", secret)) {
		t.Errorf("the error shows the secret, or cannot be written (%v): %s", jsonErr, shown)
	}
}

func TestAddMCPServer_SendsTheJSONOnStdin(t *testing.T) {
	for name, tt := range map[string]struct{ config, want string }{
		"every field":              {harborServer, harborServer},
		"white space":              {" {\r\n\t\"command\" : \"harbor mcp\",\n \"args\": [ ]\n} \n", `{"command":"harbor mcp","args":[]}`},
		"what HTML has to escape":  {`{"url":"https://mcp.example.com/?a=<b>&c='d'"}`, `{"url":"https://mcp.example.com/?a=<b>&c='d'"}`},
		"escapes":                  {`{"a":"\u003c\/\u00e9\ud83d\ude00\n\""}`, `{"a":"\u003c\/\u00e9\ud83d\ude00\n\""}`},
		"other scripts":            {"{\"a\":\"é 港 \u2028\u2029 \U0001f600\"}", "{\"a\":\"é 港 \u2028\u2029 \U0001f600\"}"},
		"bytes that are no text":   {"{\"a\":\"\xff\xfe\"}", "{\"a\":\"\xff\xfe\"}"},
		"every digit of a number":  {`{"a":[1.0,1.50,1e5,1E+05,-0,12345678901234567890123,0.1000000000000000055]}`, `{"a":[1.0,1.50,1e5,1E+05,-0,12345678901234567890123,0.1000000000000000055]}`},
		"a key twice, and unknown": {`{"b":1,"a":null,"b":true}`, `{"b":1,"a":null,"b":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeInput{}

			if err := AddMCPServer(context.Background(), r, account, "srv", json.RawMessage(tt.config)); err != nil {
				t.Fatalf("AddMCPServer: %v", err)
			}

			if len(r.calls) != 1 || r.calls[0].dir != account || r.calls[0].input != tt.want {
				t.Fatalf("claude was run with %+v; want once, for %s, with the stdin %s", r.calls, account, tt.want)
			}
			if got, want := r.calls[0].args, []string{"mcp", "add-json", "--scope", "user", "srv", "-"}; !slices.Equal(got, want) {
				t.Errorf("the arguments are %q; want %q", got, want)
			}
		})
	}
}

func TestAddMCPServer_ErrorHoldsOnlyTheExitCode(t *testing.T) {
	const unfinished = "claude did not finish adding MCP server harbor"
	for name, tt := range map[string]struct {
		answer  error
		text    string
		failure MCPAddFailure
		code    int
	}{
		"exit code 1":           {fmt.Errorf("claude mcp %s: %w", secret, exited(1)), "claude exited 1 adding MCP server harbor", MCPAddExited, 1},
		"a code of Windows":     {exited(0xC000013A), "claude exited 3221225786 adding MCP server harbor", MCPAddExited, 0xC000013A},
		"no code, after a kill": {exited(-1), unfinished, MCPAddUnfinished, -1},
		"code 0 and an error":   {exited(0), unfinished, MCPAddUnfinished, -1},
		"never started":         {fmt.Errorf("%s: %w", secret, ErrNotStarted), "claude could not be started to add MCP server harbor", MCPAddNotStarted, -1},
		"a limit of the runner": {fmt.Errorf("%s: %w", secret, context.DeadlineExceeded), unfinished, MCPAddUnfinished, -1},
		"something else":        {errors.New(secret), unfinished, MCPAddUnfinished, -1},
	} {
		t.Run(name, func(t *testing.T) {
			r := &fakeInput{answer: func(context.Context) error { return tt.answer }}

			var err error
			printed := outputtest.Of(t, func() {
				err = AddMCPServer(context.Background(), r, account, "harbor", json.RawMessage(harborServer))
			})

			wantFailure(t, err, tt.text, tt.failure, tt.code)
			if printed != "" {
				t.Errorf("AddMCPServer printed or logged %q; want nothing", printed)
			}
		})
	}
}

// A name or a server that claude cannot take is not given to it. A name with a
// hyphen in front would be an option to it.
func TestAddMCPServer_RefusesWhatClaudeCannotTake(t *testing.T) {
	long := strings.Repeat("h", 65)
	for what, tt := range map[string]struct {
		name, config string
		// shown is the name in the error.
		shown string
	}{
		"no name":                      {name: "", config: harborServer, shown: ""},
		"a hyphen":                     {name: "-", config: harborServer, shown: "-"},
		"an option":                    {name: "--scope=project", config: harborServer, shown: "--scope=project"},
		"a dot":                        {name: "harbor.api", config: harborServer, shown: "harbor.api"},
		"a blank":                      {name: "harbor api", config: harborServer, shown: "harbor api"},
		"a line end":                   {name: "harbor\n", config: harborServer, shown: "harbor "},
		"an escape character":          {name: "\x1b[2Jharbor", config: harborServer, shown: " [2Jharbor"},
		"a right-to-left override":     {name: "harbor\u202e", config: harborServer, shown: "harbor"},
		"a letter of another alphabet": {name: "hafen-ü", config: harborServer, shown: "hafen-ü"},
		"what cmd.exe acts on":         {name: "harbor&more", config: harborServer, shown: "harbor&more"},
		"65 characters":                {name: long, config: harborServer, shown: long},
		"no server":                    {name: "harbor", config: "", shown: "harbor"},
		"white space for a server":     {name: "harbor", config: " \n", shown: "harbor"},
		"a server that is cut off":     {name: "harbor", config: `{"env":"s3cret`, shown: "harbor"},
		"something behind the server":  {name: "harbor", config: `{"env":"s3cret"} s3cret`, shown: "harbor"},
		"a server that is not JSON":    {name: "harbor", config: `{"env":s3cret}`, shown: "harbor"},
	} {
		t.Run(what, func(t *testing.T) {
			r := &fakeInput{}

			err := AddMCPServer(context.Background(), r, account, tt.name, json.RawMessage(tt.config))

			wantFailure(t, err, "claude was not asked to add MCP server "+tt.shown+", because its name or its definition is missing or not valid", MCPAddNotAsked, -1)
			if len(r.calls) != 0 {
				t.Errorf("claude was run with %+v; want that it was not", r.calls)
			}
		})
	}
}

func TestAddMCPServer_TakesEveryNameThatClaudeTakes(t *testing.T) {
	for _, name := range []string{"h", "7", "_harbor", "Harbor-API_2-", strings.Repeat("h", 64)} {
		r := &fakeInput{}
		err := AddMCPServer(context.Background(), r, account, name, json.RawMessage("{}"))
		if err != nil || len(r.calls) != 1 || r.calls[0].args[4] != name {
			t.Errorf("%s: AddMCPServer = %v, after claude was run with %+v; want that it was given the name", name, err, r.calls)
		}
	}
}

// The clock of a synctest bubble moves only while everyone waits.
func TestAddMCPServer_GivesClaudeThirtySeconds(t *testing.T) {
	for name, tt := range map[string]struct {
		// limit is the caller's own, if it has one.
		limit, want time.Duration
		// answer is what claude exited with in time, while its pipes stayed open.
		answer  error
		text    string
		failure MCPAddFailure
		code    int
	}{
		"and no longer": {
			want: 30 * time.Second, text: "claude took longer than 30 seconds to add MCP server harbor, and was stopped", failure: MCPAddTimedOut, code: -1,
		},
		"or what the caller has left": {
			limit: 5 * time.Second, want: 5 * time.Second, text: "claude did not finish adding MCP server harbor", failure: MCPAddUnfinished, code: -1,
		},
		"and its exit code counts": {
			want: 30 * time.Second, answer: exited(1), text: "claude exited 1 adding MCP server harbor", failure: MCPAddExited, code: 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if tt.limit > 0 {
					ctx, cancel = context.WithTimeout(ctx, tt.limit)
					defer cancel()
				}
				r := &fakeInput{answer: func(ctx context.Context) error {
					<-ctx.Done()
					return fmt.Errorf("claude mcp %s: %w", secret, cmp.Or(tt.answer, ctx.Err()))
				}}
				start := time.Now()

				err := AddMCPServer(ctx, r, account, "harbor", json.RawMessage(harborServer))

				wantFailure(t, err, tt.text, tt.failure, tt.code)
				if took := time.Since(start); took != tt.want {
					t.Errorf("claude had %v; want %v", took, tt.want)
				}
			})
		})
	}
}

// What a fake runner's errors stand for, as a process of its own gives it.
func TestAddMCPServer_TellsHowAProcessFailed(t *testing.T) {
	const unfinished = "claude did not finish adding MCP server harbor"
	add := func(e Exec) error {
		return AddMCPServer(context.Background(), e, account, "harbor", json.RawMessage(harborServer))
	}

	t.Setenv(helperStdoutEnv, harborServer)
	t.Setenv(helperStderrEnv, "claude cannot read "+harborServer)
	t.Setenv(helperExitEnv, "1")
	for kind, e := range helperExecs(t, "print") {
		t.Run(kind+" that exits 1", func(t *testing.T) {
			wantFailure(t, add(e), "claude exited 1 adding MCP server harbor", MCPAddExited, 1)
		})
	}
	t.Run("one that takes it", func(t *testing.T) {
		if err := add(helperExec(t, "cat")); err != nil {
			t.Errorf("AddMCPServer: %v", err)
		}
	})
	t.Run("one that is not there", func(t *testing.T) {
		e := Exec{Path: filepath.Join(t.TempDir(), "s3cret", "claude.exe")}
		wantFailure(t, add(e), "claude could not be started to add MCP server harbor", MCPAddNotStarted, -1)
	})
	t.Run("one that is killed", func(t *testing.T) {
		// Windows gives one that was killed the exit code its killer names.
		if runtime.GOOS == "windows" {
			wantFailure(t, add(helperExec(t, "killed")), "claude exited 1 adding MCP server harbor", MCPAddExited, 1)
			return
		}
		wantFailure(t, add(helperExec(t, "killed")), unfinished, MCPAddUnfinished, -1)
	})
	t.Run("one that prints without end", func(t *testing.T) {
		t.Setenv(helperBytesEnv, strconv.Itoa(maxOutputBytes+1))
		wantFailure(t, add(helperExec(t, "flood")), unfinished, MCPAddUnfinished, -1)
	})
	t.Run("one that a shorter limit of the runner stops", func(t *testing.T) {
		e := helperExec(t, "hang")
		e.Timeout = 300 * time.Millisecond
		wantFailure(t, add(e), unfinished, MCPAddUnfinished, -1)
	})
}

// An Exec without a Timeout gives up after ten seconds, and AddMCPServer cannot
// change that. With MCPAddTimeout claude really has the time.
func TestAddMCPServer_LetsAProcessTakeMoreThanTenSeconds(t *testing.T) {
	if testing.Short() {
		t.Skip("waits eleven seconds for a process")
	}
	e := helperExec(t, "late")
	e.Timeout = MCPAddTimeout

	if err := AddMCPServer(context.Background(), e, account, "harbor", json.RawMessage(harborServer)); err != nil {
		t.Errorf("AddMCPServer: %v; want that a claude is waited for that takes %v", err, helperLateBy)
	}
}
