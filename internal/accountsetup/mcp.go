package accountsetup

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/rootcause"
	"github.com/dsj7419/loadline/internal/termtext"
)

const (
	// serversKey is where Claude Code keeps the MCP servers that a user added for
	// every project. A key in other letters is another one.
	serversKey = "mcpServers"
	// maxStateFile is far more than the file of any account holds.
	maxStateFile = 64 << 20
	// maxReads is how often a state file is read before Loadline gives up on it,
	// and betweenReads how long a program has to finish saving it.
	maxReads     = 3
	betweenReads = 100 * time.Millisecond
	// maxShownName is how many characters of a refused name are shown: as many as
	// a name that is not refused can have.
	maxShownName = 64

	byteOrderMark = "\xef\xbb\xbf"
)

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
func ReadMCPServers(ctx context.Context, path string) (map[string]MCPServer, error) {
	var first, found fs.FileInfo
	for read := 1; ; read++ {
		servers, err := readStateFile(path, &found)
		first = cmp.Or(first, found)
		if _, ok := errors.AsType[stateFileError](err); ok && differ(first, found) {
			err = fmt.Errorf("read %s: %w", path, errSaved)
		}
		if err == nil || read == maxReads {
			return servers, err
		}
		select {
		case <-time.After(betweenReads):
		case <-ctx.Done():
			return nil, fmt.Errorf("read %s: %w", path, ctx.Err())
		}
	}
}

// readStateFile is ReadMCPServers without another try. It sets found to the file
// as it is when the read begins, if it can be opened.
func readStateFile(path string, found *fs.FileInfo) (map[string]MCPServer, error) {
	content, err := contentOf(path, found)
	if errors.Is(err, fs.ErrNotExist) {
		err = cmp.Or(config.CheckAbsent(path), fs.ErrNotExist)
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, rootcause.Of(err))
	}
	servers, err := readServers(content)
	clear(content)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return servers, nil
}

// contentOf returns what the file at path holds, all of it as one program saved
// it. The file is open for as long as one read takes: on Windows no other program
// can put a new file in its place meanwhile. Where one can, what is read is the
// file that was there, and whole. It sets found as readStateFile does.
func contentOf(path string, found *fs.FileInfo) ([]byte, error) {
	file, err := openStateFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	before, err := file.Stat()
	if err != nil {
		return nil, err
	}
	*found = before
	if before.Size() > maxStateFile {
		return nil, fmt.Errorf("it is over %d MiB", maxStateFile>>20)
	}
	// The first read has room for all of the file and one byte, and the second
	// one has to find the end.
	content := make([]byte, before.Size()+1)
	n, err := io.ReadFull(file, content)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	after, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if int64(n) != before.Size() || differ(before, after) {
		return nil, errSaved
	}
	return content[:n], nil
}

// differ says whether a file was saved between two looks at it.
func differ(one, other fs.FileInfo) bool {
	return one.Size() != other.Size() || !one.ModTime().Equal(other.ModTime())
}

func readServers(content []byte) (map[string]MCPServer, error) {
	text := bytes.TrimPrefix(content, []byte(byteOrderMark))
	reader := serverReader{dec: json.NewDecoder(bytes.NewReader(text)), servers: map[string]MCPServer{}}
	if err := reader.read(); err != nil {
		at := int64(len(content)-len(text)) + reader.dec.InputOffset()
		return nil, fmt.Errorf("%w (near byte %d)", withoutContent(err), at)
	}
	return reader.servers, nil
}

// withoutContent returns what err says is wrong with the file. An error of the
// decoder's own quotes the file, so it goes no further than here.
func withoutContent(err error) stateFileError {
	if known, ok := errors.AsType[stateFileError](err); ok {
		return known
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errCutOff
	}
	return errNotJSON
}

// serverReader reads the MCP servers out of a state file. It has nowhere to put
// anything else of it.
type serverReader struct {
	dec     *json.Decoder
	servers map[string]MCPServer
}

func (r *serverReader) read() error {
	// A number that is passed over can be one that no float64 holds.
	r.dec.UseNumber()
	found := false
	err := r.object(func(key string) error {
		if key != serversKey {
			return r.skip()
		}
		if found {
			return errServersTwice
		}
		found = true
		return r.object(r.server)
	})
	if err != nil {
		return err
	}
	if _, err := r.dec.Token(); !errors.Is(err, io.EOF) {
		return errNotAlone
	}
	return nil
}

// object reads an object, and has member read the value of each of its keys.
func (r *serverReader) object(member func(key string) error) error {
	opening, err := r.dec.Token()
	if err != nil {
		return err
	}
	if opening != json.Delim('{') {
		return errNoObject
	}
	for {
		token, err := r.dec.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return nil // It is the closing brace: the decoder lets nothing else be here.
		}
		if err := member(key); err != nil {
			return err
		}
	}
}

func (r *serverReader) server(name string) error {
	if _, twice := r.servers[name]; twice {
		return errServerTwice
	}
	var server json.RawMessage
	if err := decodeServer(r.dec, &server); err != nil {
		return err
	}
	r.servers[name] = MCPServer{config: func() json.RawMessage { return server }}
	return nil
}

// skip passes over one value, and everything in it.
func (r *serverReader) skip() error {
	for depth := 0; ; {
		token, err := r.dec.Token()
		if err != nil {
			return err
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}

// MissingMCPServers returns the names of the MCP servers in from that to lacks,
// in order. missing are those whose name claudecli.AddMCPServer takes. refused
// are the others, as a terminal can show them: a state file can hold any name.
func MissingMCPServers(from, to map[string]MCPServer) (missing, refused []string) {
	for name := range from {
		if _, there := to[name]; there {
			continue
		}
		if claudecli.IsMCPServerName(name) {
			missing = append(missing, name)
		} else {
			refused = append(refused, shownName(name))
		}
	}
	slices.Sort(missing)
	slices.Sort(refused)
	return missing, refused
}

// shownName is a refused name for a terminal, and not all of a long one.
func shownName(name string) string {
	shown := []rune(termtext.Cell(name))
	if len(shown) > maxShownName {
		return string(shown[:maxShownName]) + "…"
	}
	return string(shown)
}

// PlanMCP returns a step for each MCP server that is missing, as
// MissingMCPServers says, in order of their names. A step says the name and
// nothing else of the server. setup is that of the account.
func PlanMCP(setup Setup, from, to map[string]MCPServer) []Step {
	missing, _ := MissingMCPServers(from, to)
	steps := make([]Step, 0, len(missing))
	for _, name := range missing {
		steps = append(steps, Step{Op: CopyMCP, Path: name, places: setup.places})
	}
	return steps
}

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
//
// The error is ErrLeadsElsewhere, as Apply returns it, and no server was tried
// after that.
func CopyMCPServers(ctx context.Context, steps []Step, from map[string]MCPServer, dir domain.ConfigDir, r claudecli.InputRunner) (copied []string, failed []*claudecli.MCPAddError, err error) {
	for _, step := range steps {
		if step.Op != CopyMCP {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		if err = step.places.check(); err != nil {
			break
		}
		var failure *claudecli.MCPAddError
		switch added := claudecli.AddMCPServer(ctx, r, dir, step.Path, configOf(from[step.Path])); {
		case added == nil:
			copied = append(copied, step.Path)
		case errors.As(added, &failure):
			failed = append(failed, failure)
		}
	}
	return copied, failed, err
}
