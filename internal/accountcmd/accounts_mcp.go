package accountcmd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dsj7419/loadline/internal/accountsetup"
	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
)

const (
	// stateFile holds an account's MCP servers. That of the main account is in
	// the home directory, and that of any other one in its folder.
	stateFile = ".claude.json"

	signInsLine  = "Loadline copies no sign-ins: if a server asks for one, run /mcp in this account.\n"
	leaveOutNote = "--no-mcp leaves them out."
)

// mcpCopy is what accounts add does about the main account's MCP servers. They
// can hold keys and tokens, so of each only the name is ever shown.
type mcpCopy struct {
	// names are the servers to copy, and servers has all of the main account's.
	names   []string
	servers map[string]accountsetup.MCPServer
	// notes and warnings say what is not copied and why, and what goes along with
	// what is.
	notes, warnings []string
	// again says that another run can copy more.
	again bool
}

// planMCPCopy finds the servers that the account lacks. Whatever is wrong with
// them, the rest of the account can be set up, so the only error is that of a
// claude that is too old to take any.
func planMCPCopy(ctx context.Context, m accountMap, layout accountsetup.Layout) (mcpCopy, error) {
	var c mcpCopy
	unreadable := func(err error) (mcpCopy, error) {
		c.warnings = append(c.warnings, fmt.Sprintf("MCP servers are not copied: %v. Run the command again once that is right; %s", err, leaveOutNote))
		c.again = true
		return c, nil
	}
	main := filepath.Join(m.home, stateFile)
	servers, err := accountsetup.ReadMCPServers(ctx, main)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		c.notes = append(c.notes, "No MCP servers are copied: there is no "+main+".")
		return c, nil
	case err != nil:
		return unreadable(err)
	case len(servers) == 0:
		return c, nil
	}
	account := filepath.Join(layout.Folder, stateFile)
	own, err := accountsetup.ReadMCPServers(ctx, account)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return unreadable(err)
	}
	missing, refused := accountsetup.MissingMCPServers(servers, own)
	if len(refused) > 0 {
		for i, name := range refused {
			refused[i] = config.QuoteLabel(name)
		}
		c.warnings = append(c.warnings, "these MCP servers are not copied, because claude takes no such name: "+strings.Join(refused, ", "))
	}
	if len(missing) == 0 {
		return c, nil
	}
	if err := checkClaudeIsThere(m.cfg.ClaudePath); err != nil {
		c.warnings = append(c.warnings, fmt.Sprintf("%s not copied: %v (config.json is %s). Then run the command again; %s",
			serversAre(missing), err, m.file.Path, leaveOutNote))
		c.again = true
		return c, nil
	}
	if err := checkClaudeTakesServers(ctx, claudecli.NewExec(m.cfg, m.home)); err != nil {
		return c, err
	}
	c.names, c.servers = missing, servers
	c.notes = append(c.notes, "The MCP servers are copied with the keys and tokens in them, to "+account+". --no-mcp leaves the servers out.")
	return c, nil
}

// checkClaudeTakesServers fails when claude is too old to add an MCP server. One
// whose version cannot be told is tried: what the account has then tells.
func checkClaudeTakesServers(ctx context.Context, claude claudecli.Exec) error {
	out, err := claude.PrintVersion(ctx)
	if err != nil {
		return nil //nolint:nilerr // Adding the servers says what is wrong with this claude.
	}
	version, ok := claudecli.ParseVersion(out)
	if !ok || version.Supported() {
		return nil
	}
	return fmt.Errorf("this claude is %s, and adding MCP servers takes %s or later. "+unchanged+". Update Claude Code and run the command again; --no-mcp leaves the servers out",
		version, claudecli.MinVersion)
}

func serversAre(names []string) string {
	if len(names) == 1 {
		return "the MCP server " + names[0] + " is"
	}
	return "the MCP servers " + strings.Join(names, ", ") + " are"
}

// checkClaudeIsThere fails, and says what to do, when there is no claude to run.
func checkClaudeIsThere(configured string) error {
	path, err := claudecli.Locate(configured)
	if err == nil {
		// Locate takes an absolute path as it is.
		_, err = exec.LookPath(path)
	}
	switch {
	case errors.Is(err, exec.ErrNotFound) && configured == "":
		return fmt.Errorf("%w%s", err, adviceNoClaude)
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w%s", err, adviceWrongPath)
	}
	return err
}

// exitCode is that of a command that has nothing else to say.
func (c mcpCopy) exitCode() int {
	if c.again {
		return console.ExitFailure
	}
	return console.ExitOK
}

// carryOut has claude add the servers, and says which of them the account has
// then. claude's own answer does not tell: it exits alike for a server that is
// there already and for one that it cannot add. ready tells whether to sign in to
// the account comes next: not where one of its paths leads elsewhere by now, or
// where claude's own file in its folder cannot be read.
func (c mcpCopy) carryOut(ctx context.Context, report accountReport, m accountMap, layout accountsetup.Layout, setup accountsetup.Setup) (code int, ready bool) {
	if len(c.names) == 0 {
		return c.exitCode(), true
	}
	servers, each := "1 MCP server", ""
	if len(c.names) > 1 {
		servers, each = fmt.Sprintf("%d MCP servers", len(c.names)), " for each"
	}
	report.line("Adding %s with claude, which can take up to %d seconds%s.", servers, claudecli.MCPAddTimeout/time.Second, each)
	copied, refusals, elsewhere := setup.CopyMCPServers(ctx, c.names, c.servers, dirOf(layout), mcpClaude(m.cfg, m.home))
	added := "claude ended as if it had added it"
	if elsewhere != nil {
		report.say("%v", elsewhere)
		added = "claude added it where " + layout.Folder + " led before, with any keys in it"
	}

	// The look at the file takes no longer than a moment, also after a Ctrl+C.
	has, err := accountsetup.ReadMCPServers(context.WithoutCancel(ctx), filepath.Join(layout.Folder, stateFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		report.say("cannot tell which MCP servers this account has now: %v. Run the command again once that is right: it adds those that are missing. %s", err, leaveOutNote)
		return console.ExitFailure, false
	}
	var there, missing []string
	for _, name := range c.names {
		if _, ok := has[name]; ok {
			there = append(there, name)
		} else {
			missing = append(missing, name)
		}
	}
	if len(there) > 0 {
		plural := "s"
		if len(there) == 1 {
			plural = ""
		}
		report.line("This account has the MCP server%s %s now.", plural, strings.Join(there, ", "))
		report.out.Printf(signInsLine)
	}
	switch {
	case len(missing) > 0:
		sayMissing(report, m, missing, copied, added, refusals)
	case elsewhere != nil:
		report.say("run the command again: it goes on from here")
	default:
		return c.exitCode(), true
	}
	return console.ExitFailure, elsewhere == nil
}

// mcpClaude is claudecli.NewExec for adding MCP servers, which claude has more
// time for.
func mcpClaude(cfg config.Config, home string) claudecli.Exec {
	claude := claudecli.NewExec(cfg, home)
	claude.Timeout = claudecli.MCPAddTimeout
	return claude
}

// sayMissing says of each server in missing what claude made of it, which is added
// for those in copied, and what can help.
func sayMissing(report accountReport, m accountMap, missing, copied []string, added string, refusals []*claudecli.MCPAddError) {
	met := map[claudecli.MCPAddFailure]bool{}
	for _, name := range missing {
		why := "Loadline stopped before claude was asked to add it"
		if slices.Contains(copied, name) {
			why = added
		}
		for _, refusal := range refusals {
			if refusal.Name == name {
				why = refusal.Error()
				met[refusal.Failure] = true
			}
		}
		report.say("MCP server %s is not in this account: %s", name, why)
	}
	again := "to add the MCP servers that are missing"
	if met[claudecli.MCPAddExited] {
		report.say("what claude said is not shown, because that can hold keys. To see it, add the server to this account yourself with claude mcp add-json, from stdin")
		again = "once that is right"
	}
	if met[claudecli.MCPAddNotStarted] {
		tried, err := claudecli.Locate(m.cfg.ClaudePath)
		if err != nil {
			tried = "claude"
		}
		report.say("the claude that Loadline tried is %s. loadline doctor shows why it does not start, and claudePath in %s names another one", tried, m.file.Path)
		again = "once that is right"
	}
	report.say("run the command again %s, or with --no-mcp, which leaves them out", again)
}
