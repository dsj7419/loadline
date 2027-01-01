package daemontest

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/dsj7419/loadline/internal/domain"
)

// The commands the server runs claude with.
const (
	AgentsCommand = "agents --json --all"
	AuthCommand   = "auth status --json"
)

// Claude stands in for the claude binary: it answers `agents` and
// `auth status` for each config dir with canned output, and records every
// call.
type Claude struct {
	// Answer, when set, is asked before each call is answered. An output or an
	// error that it returns is the answer.
	Answer func(Call) (output string, err error)

	mu     sync.Mutex
	agents map[domain.ConfigDir]string
	calls  []Call
}

// Call is one run of claude.
type Call struct {
	Dir     domain.ConfigDir
	Command string
}

// Run answers as `claude args` does for dir's account.
func (c *Claude) Run(_ context.Context, dir domain.ConfigDir, args ...string) ([]byte, error) {
	call := Call{Dir: dir, Command: strings.Join(args, " ")}
	c.mu.Lock()
	c.calls = append(c.calls, call)
	agents := c.agents[dir]
	c.mu.Unlock()

	if c.Answer != nil {
		if output, err := c.Answer(call); output != "" || err != nil {
			return []byte(output), err
		}
	}
	switch call.Command {
	case AgentsCommand:
		return []byte(cmp.Or(agents, "[]")), nil
	case AuthCommand:
		return []byte(`{"loggedIn":true,"authMethod":"claude.ai","email":"dev@example.com"}`), nil
	default:
		return nil, fmt.Errorf("unexpected claude %s", call.Command)
	}
}

// SetAgents has each `claude agents` for dir answer output from now on.
func (c *Claude) SetAgents(dir domain.ConfigDir, output string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.agents == nil {
		c.agents = make(map[domain.ConfigDir]string)
	}
	c.agents[dir] = output
}

// Calls returns the calls so far, in order.
func (c *Claude) Calls() []Call {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}
