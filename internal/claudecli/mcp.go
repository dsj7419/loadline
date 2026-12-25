package claudecli

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// InputRunner runs claude as Runner does, with input on its stdin. Its error
// wraps ErrNotStarted when claude never ran, and carries the exit code of a
// claude that exited with one, as that of Exec.RunWithInput does.
type InputRunner interface {
	RunWithInput(ctx context.Context, dir domain.ConfigDir, input []byte, args ...string) ([]byte, error)
}

// MCPAddTimeout is how long claude may take to add one MCP server.
const MCPAddTimeout = 30 * time.Second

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

func (*MCPAddError) Error() string { return "" }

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
func AddMCPServer(context.Context, InputRunner, domain.ConfigDir, string, json.RawMessage) error {
	return errors.ErrUnsupported
}
