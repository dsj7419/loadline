package claudecli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/termtext"
)

// InputRunner runs claude as Runner does, with input on its stdin. Its error
// wraps ErrNotStarted when claude never ran, and carries the exit code of a
// claude that exited with one, as that of Exec.RunWithInput does.
type InputRunner interface {
	RunWithInput(ctx context.Context, dir domain.ConfigDir, input []byte, args ...string) ([]byte, error)
}

// MCPAddTimeout is how long claude may take to add one MCP server.
const MCPAddTimeout = 30 * time.Second

// noExitCode is the Code of an MCPAddError without an exit code.
const noExitCode = -1

// mcpServerName is what claude takes for the name of an MCP server: letters,
// digits, hyphens and underscores. A hyphen in front would read as an option of
// claude's own.
var mcpServerName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$`)

// IsMCPServerName reports whether AddMCPServer takes name.
func IsMCPServerName(name string) bool { return mcpServerName.MatchString(name) }

// MCPAddFailure is how it came that claude did not add an MCP server.
type MCPAddFailure uint8

const (
	// MCPAddUnfinished is a claude that ended in another way than those below:
	// the caller gave up on it, say, or something else stopped it.
	MCPAddUnfinished MCPAddFailure = iota
	// MCPAddNotAsked is a server that claude was not run for: claude takes no
	// such name, or there is no JSON of the server.
	MCPAddNotAsked
	// MCPAddNotStarted is a claude that never ran.
	MCPAddNotStarted
	// MCPAddTimedOut is a claude that was stopped after MCPAddTimeout.
	MCPAddTimedOut
	// MCPAddExited is a claude that exited with the error's Code.
	MCPAddExited
)

// MCPAddError says that claude did not report an MCP server as added, and holds
// nothing of what claude printed or was given but the server's name. claude
// exits with the same code for a server that is there already as for one it
// cannot read, so the error does not say why. Nor does it say that the account
// lacks the server: only the account's own file does.
type MCPAddError struct {
	Name    string
	Failure MCPAddFailure
	// Code is claude's exit code for MCPAddExited, and otherwise -1.
	Code int
}

func (e *MCPAddError) Error() string {
	switch e.Failure {
	case MCPAddNotAsked:
		return "claude was not asked to add MCP server " + e.Name + ", because its name or its definition is missing or not valid"
	case MCPAddNotStarted:
		return "claude could not be started to add MCP server " + e.Name
	case MCPAddTimedOut:
		return fmt.Sprintf("claude took longer than %d seconds to add MCP server %s, and was stopped", MCPAddTimeout/time.Second, e.Name)
	case MCPAddExited:
		return fmt.Sprintf("claude exited %d adding MCP server %s", e.Code, e.Name)
	default:
		return "claude did not finish adding MCP server " + e.Name
	}
}

// AddMCPServer has claude add the MCP server name, for every project, to the
// account in dir. config is the server's JSON object, and claude gets it with
// nothing changed but the white space between its parts. It can hold keys and
// tokens, so claude gets it on stdin: the arguments of a program are there for
// every other one to see. What claude starts can still read claude's stdin, and
// where claude is a claude.cmd, claude itself is what cmd.exe starts.
//
// Any failure is an *MCPAddError. It does not wrap what r returned, which quotes
// claude's stderr. A name that IsMCPServerName refuses, or a config that is no
// JSON, is not given to claude.
//
// claude has MCPAddTimeout. A shorter limit of r's own ends it sooner: that of
// an Exec has to be set to MCPAddTimeout, as it is ten seconds otherwise.
func AddMCPServer(ctx context.Context, r InputRunner, dir domain.ConfigDir, name string, config json.RawMessage) error {
	failed := &MCPAddError{Name: termtext.Cell(name), Failure: MCPAddUnfinished, Code: noExitCode}
	// Not json.Marshal, which would write <, > and & as escapes.
	var compact bytes.Buffer
	if !IsMCPServerName(name) || json.Compact(&compact, config) != nil {
		failed.Failure = MCPAddNotAsked
		return failed
	}

	limited, cancel := context.WithTimeout(ctx, MCPAddTimeout)
	defer cancel()
	_, err := r.RunWithInput(limited, dir, compact.Bytes(), "mcp", "add-json", "--scope", "user", name, "-")

	var exit exitCoder
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotStarted):
		failed.Failure = MCPAddNotStarted
	case errors.As(err, &exit) && exit.ExitCode() > 0:
		failed.Failure, failed.Code = MCPAddExited, exit.ExitCode()
	case ctx.Err() == nil && limited.Err() != nil:
		failed.Failure = MCPAddTimedOut
	}
	return failed
}
