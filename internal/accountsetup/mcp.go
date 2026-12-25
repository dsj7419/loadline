package accountsetup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/domain"
)

// serversKey is where Claude Code keeps the MCP servers that a user added for
// every project.
const serversKey = "mcpServers"

// stateFileError is what is wrong with a state file. These are all there are, so
// none holds anything of the file.
type stateFileError string

const (
	errSaved        stateFileError = "it was saved while Loadline read it, so try again"
	errCutOff       stateFileError = "it is broken: it ends before its JSON does"
	errNotJSON      stateFileError = "it is broken: it is not JSON that Loadline can read"
	errNoObject     stateFileError = "it has something else where a JSON object belongs"
	errNotAlone     stateFileError = "it is broken: something follows its JSON object"
	errServersTwice stateFileError = "it has " + serversKey + " twice"
	errServerTwice  stateFileError = "it has two MCP servers of one name"
)

func (e stateFileError) Error() string { return string(e) }

// MCPServer is what a state file has for one MCP server, keys and tokens
// included. Only this package gets at that. config is a func because package fmt
// prints all that a value holds, in unexported fields too, but of a func only the
// address. A String method would not do: fmt calls none on what it finds in an
// unexported field.
type MCPServer struct{ config func() json.RawMessage }

// configOf is what the state file has for server, or nothing for the zero
// MCPServer.
func configOf(server MCPServer) json.RawMessage {
	if server.config == nil {
		return nil
	}
	return server.config()
}

// openStateFile opens a state file, and decodeServer reads what one MCP server
// is. Tests replace the first to save the file while it is read, and the second
// to see all that is taken out of it.
var (
	openStateFile = func(path string) (openFile, error) { return os.Open(filepath.Clean(path)) }
	decodeServer  = func(from *json.Decoder, server *json.RawMessage) error { return from.Decode(server) }
)

// openFile is a file that openStateFile opened.
type openFile interface {
	io.ReadCloser
	Stat() (fs.FileInfo, error)
}

// ReadMCPServers returns the MCP servers that the account whose state file is at
// path has for every project, each as it is written there. path is
// ~/.claude.json for the main account and .claude.json in its folder for every
// other one. Nothing else of the file is kept, and it is never written.
//
// The error wraps fs.ErrNotExist when there is no such file. The caller has to
// say what that means: a new account has none yet, but the main account should
// have one. A link that leads nowhere is another error, as the user has a file
// then.
//
// The file holds much that is the user's own. So an error says which file, what
// is wrong with it and near which byte, and nothing of what is there.
//
// Sessions of the account save the file often, and can write into it while it is
// open here. So it is read in one go and closed before anything is done with it.
// When it was saved meanwhile, is broken or missing, or cannot be read, it is read
// again after a moment, three times in all. ctx ends that wait. A file that was
// saved between these reads is not called broken, as each can have found it half
// written.
func ReadMCPServers(context.Context, string) (map[string]MCPServer, error) {
	return nil, errors.ErrUnsupported
}

// readStateFile is ReadMCPServers without another try. It sets found to the file
// as it is when the read begins, if it can be opened.
func readStateFile(string, *fs.FileInfo) (map[string]MCPServer, error) {
	return nil, errors.ErrUnsupported
}

// readServers returns the MCP servers in content, a state file's.
func readServers([]byte) (map[string]MCPServer, error) { return nil, errors.ErrUnsupported }

// serverReader reads the MCP servers out of a state file. It has nowhere to put
// anything else of it.
type serverReader struct {
	dec     *json.Decoder
	servers map[string]MCPServer
}

// MissingMCPServers returns the names of the MCP servers in from that to lacks,
// in order. missing are those that claude takes. refused are the others, as a
// terminal can show them: a file can hold a name that claude takes no more, or
// never did.
func MissingMCPServers(_, _ map[string]MCPServer) (missing, refused []string) { return nil, nil }

// PlanMCP returns a step for each MCP server in from that to lacks and claude
// takes, in order of their names. A step says the name and nothing else of the
// server.
func PlanMCP(_, _ map[string]MCPServer) []Step { return nil }

// CopyMCPServers takes the CopyMCP steps among steps: it has claude add each of
// these servers, as from has it, to the account in dir. It goes on past one that
// fails. Those in neither list were not tried, because ctx ended: that stops the
// claude at work, whose server is among the failed, and no other is started.
//
// Each server has claudecli.MCPAddTimeout, and the caller has to give r a limit
// no shorter than that: the Timeout of a claudecli.Exec is ten seconds when it
// is not set.
//
// A server that failed can have been added all the same, or by a session of the
// account in the meantime. What the account has is in its own file.
func CopyMCPServers(context.Context, []Step, map[string]MCPServer, domain.ConfigDir, claudecli.InputRunner) (copied []string, failed []*claudecli.MCPAddError) {
	return nil, nil
}
