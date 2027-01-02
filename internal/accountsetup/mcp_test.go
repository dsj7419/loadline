package accountsetup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/hermetictest"
	"github.com/dsj7419/loadline/internal/outputtest"
	"github.com/dsj7419/loadline/internal/vartest"
)

// secret is in everything in testdata/claude.json that must not come out.
const secret = "s3cret"

// The servers of testdata/claude.json, as they are written there.
const (
	tideWritten = `{
      "type": "http",
      "url": "https://mcp.example.com/tide?key=s3cret-query&unit=<m>",
      "headers": { "Authorization": "Bearer s3cret-header" },
      "headersHelper": "tide-headers --key s3cret-helper",
      "oauth": { "clientId": "s3cret-client", "callbackPort": 41001 },
      "timeout": 3.0e4
    }`
	oldWritten    = `{ "command": "s3cret-old" }`
	harborWritten = `{
      "type": "stdio",
      "command": "harbor-mcp",
      "args": [ "--token", "s3cret-argument", "--größe", "\u003cXL\u003e" ],
      "env": { "HARBOR_TOKEN": "s3cret-env" }
    }`
)

// The same two servers as claude is to get them.
const (
	tideSent = `{"type":"http","url":"https://mcp.example.com/tide?key=s3cret-query&unit=<m>","headers":{"Authorization":"Bearer s3cret-header"},` +
		`"headersHelper":"tide-headers --key s3cret-helper","oauth":{"clientId":"s3cret-client","callbackPort":41001},"timeout":3.0e4}`
	harborSent = `{"type":"stdio","command":"harbor-mcp","args":["--token","s3cret-argument","--größe","\u003cXL\u003e"],"env":{"HARBOR_TOKEN":"s3cret-env"}}`
)

// stateFile is testdata/claude.json, with the line ends it has in the repository.
func stateFile(tb testing.TB) []byte {
	tb.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", "claude.json"))
	if err != nil {
		tb.Fatal(err)
	}
	return bytes.ReplaceAll(content, []byte("\r\n"), []byte("\n"))
}

// stateFileOf makes a state file that holds content, and returns its path.
func stateFileOf(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), ".claude.json")
	fileAt(t, path, content)
	return path
}

// written is what servers hold, for a comparison.
func written(servers map[string]MCPServer) map[string]string {
	held := make(map[string]string, len(servers))
	for name, server := range servers {
		held[name] = string(configOf(server))
	}
	return held
}

// read is ReadMCPServers under a clock of its own, on which no wait takes time.
func read(t *testing.T, path string) (servers map[string]MCPServer, err error) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) { servers, err = ReadMCPServers(t.Context(), path) })
	return servers, err
}

func wantServers(t *testing.T, path string, want map[string]string) {
	t.Helper()
	servers, err := read(t, path)
	if err != nil || servers == nil || !maps.Equal(written(servers), want) {
		t.Errorf("ReadMCPServers = %v, %v;\nwant %v", written(servers), err, want)
	}
}

// allForms is err in every form that a caller can print it in, and that of each
// error in it.
func allForms(err error) string {
	var shown strings.Builder
	for ; err != nil; err = errors.Unwrap(err) {
		fmt.Fprintf(&shown, "%v\n%+v\n%#v\n%q\n%s\n", err, err, err, err, err)
	}
	return shown.String()
}

// Claude Code's file has the servers of single projects too, and the account's
// own sign-in. None of that is taken out of the file.
func TestReadMCPServers_OnlyTheExactKey(t *testing.T) {
	var decoded []string
	decode := decodeServer
	vartest.Set(t, &decodeServer, func(from *json.Decoder, server *json.RawMessage) error {
		err := decode(from, server)
		decoded = append(decoded, string(*server))
		return err
	})
	path := stateFileOf(t, string(stateFile(t)))

	wantServers(t, path, map[string]string{"tide": tideWritten, "old.entry": oldWritten, "harbor": harborWritten})

	if want := []string{tideWritten, oldWritten, harborWritten}; !slices.Equal(decoded, want) {
		t.Errorf("taken out of the file were\n%q;\nwant the servers alone:\n%q", decoded, want)
	}
	var fields []reflect.Type
	for field := range reflect.TypeFor[serverReader]().Fields() {
		fields = append(fields, field.Type)
	}
	if want := []reflect.Type{reflect.TypeFor[*json.Decoder](), reflect.TypeFor[map[string]MCPServer]()}; !slices.Equal(fields, want) {
		t.Errorf("what reads the file has fields of the types %v; want %v, so that it can keep nothing else", fields, want)
	}
}

func TestReadMCPServers_PassesOverAnything(t *testing.T) {
	const servers = `"mcpServers":{"harbor":{}}`
	want := map[string]string{"harbor": "{}"}
	for name, value := range map[string]string{
		"a long text":                  `"` + strings.Repeat("s3cret ", 1<<20) + `"`,
		"many values":                  `[` + strings.Repeat(`{"a":[]},`, 1<<17) + `0]`,
		"many levels":                  strings.Repeat(`[`, 9000) + strings.Repeat(`]`, 9000),
		"a number beyond any float64":  `-12e34567`,
		"a text":                       `"mcpServers"`,
		"true":                         `true`,
		"null":                         `null`,
		"an empty object":              `{}`,
		"an empty array":               `[]`,
		"an object with that key":      `{"mcpServers":{"decoy":{}},"mcpServers":1}`,
		"an array of objects with it":  `[{"mcpServers":{"decoy":{}}}]`,
		"brackets in a text and a key": `{"]}":"{[\""}`,
	} {
		t.Run(name, func(t *testing.T) {
			wantServers(t, stateFileOf(t, `{"a":`+value+`,`+servers+`}`), want)
			wantServers(t, stateFileOf(t, `{`+servers+`,"a":`+value+`}`), want)
			// The same key twice is Claude Code's to make sense of.
			wantServers(t, stateFileOf(t, `{"a":`+value+`,`+servers+`,"a":`+value+`}`), want)
		})
	}
}

func TestReadMCPServers_KeepsAServerAsItIsWritten(t *testing.T) {
	const server = "{ \"a\":\t[1.0, 1E+05,-0,12345678901234567890123 ] ,\r\n\"<é>\" : \"\\u003c\\/&\u2028\xff\" , \"a\":null}"
	wantServers(t, stateFileOf(t, `{"mcpServers":{"\u0068arbor" : `+server+` , "Harbor":[ "no object" ], "":7}}`),
		map[string]string{"harbor": server, "Harbor": `[ "no object" ]`, "": "7"})
	wantServers(t, stateFileOf(t, "\ufeff{\"mcpS\\u0065rvers\":{\"harbor\":{}}}\r\n\t "), map[string]string{"harbor": "{}"})
}

func TestReadMCPServers_NoServersAreNoError(t *testing.T) {
	for _, content := range []string{"{}", `{"numStartups":1}`, `{"mcpServers":{}}`} {
		wantServers(t, stateFileOf(t, content), map[string]string{})
	}
}

func TestReadMCPServers_SaysThatThereIsNoFile(t *testing.T) {
	for _, path := range []string{filepath.Join(t.TempDir(), ".claude.json"), filepath.Join(t.TempDir(), ".claude-b", ".claude.json")} {
		opened := meddle(t, func(int, fileCall) error { return nil })
		var servers map[string]MCPServer
		var err error

		wait := waited(t, func(ctx context.Context) { servers, err = ReadMCPServers(ctx, path) })

		if want := "read " + path + ": file does not exist"; servers != nil || !errors.Is(err, fs.ErrNotExist) || err.Error() != want {
			t.Errorf("ReadMCPServers = %v, %v; want %s, which wraps fs.ErrNotExist", servers, err, want)
		}
		if *opened != 3 || wait != 200*time.Millisecond {
			t.Errorf("looked for the file %d times, and waited for %v; want three times, and 200 ms", *opened, wait)
		}
	}
}

// A caller that takes the account for one without servers would copy none, or
// all of them again.
func TestReadMCPServers_AFileThatIsGoneForAMomentIsNotMissing(t *testing.T) {
	for name, gone := range map[string][]int{
		"the first time": {1}, "the first two times": {1, 2}, "the second time, after it was cut off": {2},
	} {
		t.Run(name, func(t *testing.T) {
			path := stateFileOf(t, saved(1, "")[:20000])
			back := gone[len(gone)-1] + 1
			opened := meddle(t, func(opened int, call fileCall) error {
				switch {
				case call != open:
				case opened == gone[0]:
					filetest.Remove(t, path)
				case opened == back:
					fileAt(t, path, saved(2, ""))
				}
				return nil
			})

			servers, err := read(t, path)

			wantSaved(t, servers, err, 2)
			if *opened != back {
				t.Errorf("the file was looked for %d times; want %d", *opened, back)
			}
		})
	}
}

func TestReadMCPServers_ABrokenLinkIsNotAMissingFile(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, folder, path string) (link string){
		"the file": func(t *testing.T, folder, path string) string {
			t.Helper()
			folderAt(t, folder)
			fspermtest.Symlink(t, path, filepath.Join(filepath.Dir(folder), "dotfiles", ".claude.json"))
			return path
		},
		"its folder": func(t *testing.T, folder, _ string) string {
			t.Helper()
			target := filepath.Join(filepath.Dir(folder), "dotfiles")
			folderAt(t, target)
			linkAt(t, folder, target)
			filetest.Remove(t, target)
			return folder
		},
	} {
		t.Run(name, func(t *testing.T) {
			folder := filepath.Join(t.TempDir(), ".claude-b")
			path := filepath.Join(folder, ".claude.json")
			link := breakIt(t, folder, path)

			servers, err := read(t, path)

			if want := "read " + path + ": " + link + " is a link, and its target is not there"; servers != nil || err == nil || err.Error() != want {
				t.Errorf("ReadMCPServers = %v, %v; want %s", servers, err, want)
			}
			if errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the error wraps fs.ErrNotExist, as if the account had no file: %v", err)
			}
		})
	}
}

func TestReadMCPServers_RefusesDuplicates(t *testing.T) {
	const twoServers, twoKeys = "it has two MCP servers of one name", "it has mcpServers twice"
	for name, tt := range map[string]struct {
		content, want string
		near          int
	}{
		"a server's name":                        {`{"mcpServers":{"harbor":{"a":"s3cret"},"tide":{},"harbor":{"a":"s3cret"}}}`, twoServers, 57},
		"a server's name, written another way":   {`{"mcpServers":{"harbor":{},"h\u0061rbor":{}}}`, twoServers, 40},
		"the key":                                {`{"mcpServers":{"harbor":{}},"a":1,"mcpServers":{"tide":{}}}`, twoKeys, 46},
		"the key, with no server the first time": {`{"mcpServers":{},"mcpServers":{"tide":{}}}`, twoKeys, 29},
	} {
		t.Run(name, func(t *testing.T) { wantRefused(t, tt.content, tt.want, tt.near) })
	}
}

// wantRefused checks that a state file that holds content is refused for want,
// near that byte, and that the error holds no more. How near is up to the
// decoder: before the next part or after the comma or colon in front of it.
func wantRefused(t *testing.T, content, want string, near int) {
	t.Helper()
	path := stateFileOf(t, content)
	servers, err := read(t, path)
	if err == nil {
		t.Fatalf("ReadMCPServers = %v; want that it is refused, as %s", written(servers), want)
	}
	texts := make([]string, 0, 2)
	for _, at := range []int{near, near + 1} {
		texts = append(texts, fmt.Sprintf("read %s: %s (near byte %d)", path, want, at))
	}
	if servers != nil || !slices.Contains(texts, err.Error()) {
		t.Errorf("ReadMCPServers = %v, %v;\nwant %s", written(servers), err, texts[0])
	}
	if forms := allForms(err); strings.Contains(forms, secret) {
		t.Errorf("the error shows the secret: %s", forms)
	}
}

func TestReadMCPServers_RefusesWhatIsNotOneObject(t *testing.T) {
	const (
		cutOff   = "it is broken: it ends before its JSON does"
		notJSON  = "it is broken: it is not JSON that Loadline can read"
		noObject = "it has something else where a JSON object belongs"
		notAlone = "it is broken: something follows its JSON object"
	)
	for name, tt := range map[string]struct {
		content, want string
		near          int
	}{
		"an empty file":                       {"", cutOff, 0},
		"a byte order mark alone":             {"\ufeff", cutOff, 3},
		"cut off after a server":              {`{"mcpServers":{"harbor":{"a":"s3cret"}`, cutOff, 38},
		"cut off after all of them":           {`{"mcpServers":{"harbor":{}}`, cutOff, 27},
		"cut off in a server":                 {`{"mcpServers":{"harbor":{"a":"s3cret`, cutOff, 23},
		"cut off before them":                 {`{"primaryApiKey":"s3cret`, cutOff, 16},
		"an array":                            {`["s3cret"]`, noObject, 1},
		"a text":                              {`"s3cret"`, noObject, 8},
		"null":                                {`null`, noObject, 4},
		"servers in an array":                 {`{"mcpServers":["s3cret"]}`, noObject, 15},
		"no servers but null":                 {`{"mcpServers":null}`, noObject, 18},
		"a letter where a value belongs":      {`{"primaryApiKey":s3cret}`, notJSON, 16},
		"a letter in a server":                {`{"mcpServers":{"harbor":{"a":s3cret}}}`, notJSON, 23},
		"a server with no value":              {`{"mcpServers":{"s3cret"}}`, notJSON, 23},
		"a bracket that closes another":       {`{"a":["s3cret"}}`, notJSON, 14},
		"UTF-16":                              {"\xff\xfe{\x00}\x00", notJSON, 0},
		"zeros, as a crash can leave":         {strings.Repeat("\x00", 100), notJSON, 0},
		"another object behind it":            {`{"mcpServers":{}} {"s3cret":1}`, notAlone, 19},
		"a letter behind it":                  {`{"mcpServers":{}}s3cret`, notAlone, 17},
		"a comma behind it":                   {`{"mcpServers":{}},`, notAlone, 17},
		"a brace too many":                    {`{"mcpServers":{}}}`, notAlone, 17},
		"a text behind it that is cut off":    {`{"mcpServers":{}}"s3cret`, notAlone, 17},
		"a file written over a longer one":    {`{"mcpServers":{}}` + "\n" + `harbor":{"a":"s3cret"}}}`, notAlone, 17},
		"a mark of another file in the first": {"\ufeff\ufeff{}", notJSON, 3},
	} {
		t.Run(name, func(t *testing.T) { wantRefused(t, tt.content, tt.want, tt.near) })
	}
}

func TestReadMCPServers_ErrorsHoldNothingOfTheFile(t *testing.T) {
	content := stateFile(t)
	refusals := 0
	try := func(what string, content []byte) {
		servers, err := readServers(content)
		if err == nil {
			return
		}
		refusals++
		if servers != nil || !saysNothing.MatchString(err.Error()) || strings.Contains(allForms(err), secret) {
			t.Errorf("%s: %d servers, and the error %s", what, len(servers), allForms(err))
		}
	}
	printed := outputtest.Of(t, func() {
		end := len(bytes.TrimSpace(content))
		for length := range end {
			try(fmt.Sprintf("cut off after %d bytes", length), content[:length])
		}
		if refusals != end {
			t.Errorf("%d of %d files that are cut off were refused; want all", refusals, end)
		}
		try("many levels, which a decoder can refuse", []byte(strings.Repeat(`{"s3cret":`, 20000)))
		for at := range content {
			for _, other := range []byte("s\"\\{}[]:,0\x00\xff") {
				changed := bytes.Clone(content)
				changed[at] = other
				try(fmt.Sprintf("%q at byte %d", other, at), changed)
			}
		}
	})
	if printed != "" {
		t.Errorf("printed or logged was %.200q; want nothing", printed)
	}
}

// saysNothing is what the error of a state file's content can be: every sentence
// there is.
var saysNothing = regexp.MustCompile(`^(` +
	regexp.QuoteMeta(string(errCutOff)) + `|` + regexp.QuoteMeta(string(errNotJSON)) + `|` + regexp.QuoteMeta(string(errNoObject)) + `|` +
	regexp.QuoteMeta(string(errNotAlone)) + `|` + regexp.QuoteMeta(string(errServersTwice)) + `|` + regexp.QuoteMeta(string(errServerTwice)) +
	`) \(near byte \d+\)$`)

func TestReadMCPServers_RefusesAHugeFile(t *testing.T) {
	const mib = 1 << 20
	path := stateFileOf(t, `{"mcpServers":{"harbor":{}}}`+strings.Repeat(" ", 64*mib-28))
	wantServers(t, path, map[string]string{"harbor": "{}"})
	appendTo(t, path, " ")
	meddle(t, func(_ int, call fileCall) error {
		if call == firstRead {
			t.Error("the file is read; want that a look at its size is enough")
		}
		return nil
	})

	servers, err := read(t, path)

	if want := "read " + path + ": it is over 64 MiB"; servers != nil || err == nil || err.Error() != want {
		t.Errorf("ReadMCPServers = %d servers, %v; want %s", len(servers), err, want)
	}
}

func TestReadMCPServers_SaysWhatTheSystemSaid(t *testing.T) {
	path := t.TempDir()

	servers, err := read(t, path)

	if servers != nil || err == nil || !strings.HasPrefix(err.Error(), "read "+path+": ") || strings.Contains(err.Error(), "JSON") {
		t.Errorf("ReadMCPServers of a folder = %v, %v; want what the system says of it", servers, err)
	}
	if strings.Count(err.Error(), path) != 1 {
		t.Errorf("ReadMCPServers: %v; want the path once", err)
	}
}

// fileCall is a call that reading a state file once takes.
type fileCall int

const (
	open fileCall = iota
	firstStat
	firstRead
	secondRead
	secondStat
	closing
)

// meddledFile is an open state file. with is called before each of its calls, and
// can have the call fail.
type meddledFile struct {
	openFile
	with         func(call fileCall) error
	stats, reads int
}

func (f *meddledFile) Stat() (fs.FileInfo, error) {
	call := firstStat
	if f.stats++; f.stats > 1 {
		call = secondStat
	}
	if err := f.with(call); err != nil {
		return nil, err
	}
	return f.openFile.Stat()
}

func (f *meddledFile) Read(p []byte) (int, error) {
	call := firstRead
	if f.reads++; f.reads > 1 {
		call = secondRead
	}
	if err := f.with(call); err != nil {
		return 0, err
	}
	return f.openFile.Read(p)
}

func (f *meddledFile) Close() error { return errors.Join(f.with(closing), f.openFile.Close()) }

// meddle has with called before each call that reading a state file takes, with
// how often the file has been opened. It returns that number.
func meddle(t *testing.T, with func(opened int, call fileCall) error) *int {
	t.Helper()
	opened, previous := 0, openStateFile
	vartest.Set(t, &openStateFile, func(path string) (openFile, error) {
		opened++
		if err := with(opened, open); err != nil {
			return nil, err
		}
		file, err := previous(path)
		return &meddledFile{openFile: file, with: func(call fileCall) error { return with(opened, call) }}, err
	})
	return &opened
}

// waited runs run under a clock of its own, and returns how long it waited.
func waited(t *testing.T, run func(ctx context.Context)) (wait time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		run(t.Context())
		wait = time.Since(start)
	})
	return wait
}

// saved is a state file after so many saves of Claude Code. Its two servers have
// the same key, a new one each time.
func saved(saves int, more string) string {
	key := strings.Repeat(strconv.Itoa(saves), 20000)
	return fmt.Sprintf(`{"numStartups":%d,"mcpServers":{"harbor":{"key":"%s"},"tide":{"key":"%s"}}}%s`, saves, key, key, more)
}

// wantSaved checks that servers are those of saved(saves).
func wantSaved(t *testing.T, servers map[string]MCPServer, err error, saves int) {
	t.Helper()
	server := `{"key":"` + strings.Repeat(strconv.Itoa(saves), 20000) + `"}`
	if want := map[string]string{"harbor": server, "tide": server}; err != nil || !maps.Equal(written(servers), want) {
		t.Errorf("ReadMCPServers = %d servers, %v; want harbor and tide as they are after %d saves", len(servers), err, saves)
	}
}

// Claude Code writes into the file itself when it cannot put a new one in its
// place. What is read then can be half of the one state and half of the other,
// and still be JSON.
func TestReadMCPServers_ReadsAFileAgainThatWasSavedMeanwhile(t *testing.T) {
	for name, tt := range map[string]struct {
		first, second string
		sameTime      bool
	}{
		"as long as before":                 {first: saved(1, ""), second: saved(2, "")},
		"longer":                            {first: saved(1, ""), second: saved(2, " \n")},
		"shorter":                           {first: saved(1, " \n"), second: saved(2, "")},
		"longer, at what is the same time":  {first: saved(1, ""), second: saved(2, " \n"), sameTime: true},
		"shorter, at what is the same time": {first: saved(1, " \n"), second: saved(2, ""), sameTime: true},
	} {
		for when, during := range map[string]fileCall{"before it is read": firstRead, "before its end is found": secondRead, "after it is read": secondStat} {
			t.Run(name+", "+when, func(t *testing.T) {
				path := stateFileOf(t, tt.first)
				hourAgo := time.Now().Add(-time.Hour)
				setTime(t, path, hourAgo)
				opened := meddle(t, func(opened int, call fileCall) error {
					if opened == 1 && call == during {
						fileAt(t, path, tt.second)
						if tt.sameTime {
							setTime(t, path, hourAgo)
						}
					}
					return nil
				})
				var servers map[string]MCPServer
				var err error

				wait := waited(t, func(ctx context.Context) { servers, err = ReadMCPServers(ctx, path) })

				wantSaved(t, servers, err, 2)
				if *opened != 2 || wait != 100*time.Millisecond {
					t.Errorf("read %d times with %v between; want twice with 100 ms", *opened, wait)
				}
			})
		}
	}
}

func setTime(t *testing.T, path string, at time.Time) {
	t.Helper()
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

// What is open is still the file that was there, whole. On Windows nobody can do
// this to an open file, so it gets another name first.
func TestReadMCPServers_TakesTheFileThatANewOneHasReplaced(t *testing.T) {
	path := stateFileOf(t, saved(1, ""))
	old, opened := path+".old", 0
	vartest.Set(t, &openStateFile, func(path string) (openFile, error) {
		opened++
		if err := os.Rename(path, old); err != nil {
			t.Fatal(err)
		}
		fileAt(t, path, saved(2, " "))
		return os.Open(old)
	})

	servers, err := read(t, path)

	wantSaved(t, servers, err, 1)
	if opened != 1 {
		t.Errorf("the file was read %d times; want once", opened)
	}
}

func TestReadMCPServers_GivesUpAfterThreeReads(t *testing.T) {
	gone := errors.New("the drive is gone")
	for name, tt := range map[string]struct {
		content string
		meddle  func(t *testing.T, path string, opened int, call fileCall) error
		want    string
	}{
		"on one that is saved all the time": {
			content: saved(0, ""),
			meddle: func(t *testing.T, path string, opened int, call fileCall) error {
				t.Helper()
				if call == secondRead {
					fileAt(t, path, saved(opened, strings.Repeat(" ", opened)))
				}
				return nil
			},
			want: "it was saved while Loadline read it, so try again",
		},
		"on one that has nothing in it": {
			content: "",
			meddle:  func(*testing.T, string, int, fileCall) error { return nil },
			want:    "it is broken: it ends before its JSON does (near byte 0)",
		},
		"on one that the system cannot open": {
			meddle: func(_ *testing.T, path string, _ int, _ fileCall) error {
				return &fs.PathError{Op: "open", Path: path, Err: gone}
			},
			want: "the drive is gone",
		},
		"on one that is saved each time and that the system cannot read in the end": {
			content: saved(0, ""),
			meddle: func(t *testing.T, path string, opened int, call fileCall) error {
				t.Helper()
				if call == open {
					fileAt(t, path, saved(opened, "")[:10000*opened])
				}
				if opened == 3 && call == firstRead {
					return &fs.PathError{Op: "read", Path: path, Err: gone}
				}
				return nil
			},
			want: "the drive is gone",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := stateFileOf(t, tt.content)
			opened := meddle(t, func(opened int, call fileCall) error { return tt.meddle(t, path, opened, call) })
			var servers map[string]MCPServer
			var err error

			wait := waited(t, func(ctx context.Context) { servers, err = ReadMCPServers(ctx, path) })

			if want := "read " + path + ": " + tt.want; servers != nil || err == nil || err.Error() != want {
				t.Errorf("ReadMCPServers = %d servers, %v; want %s", len(servers), err, want)
			}
			if *opened != 3 || wait != 200*time.Millisecond {
				t.Errorf("read %d times, and waited for %v; want three times, and 200 ms", *opened, wait)
			}
		})
	}
}

func TestReadMCPServers_ReadsAgainAfterAFailure(t *testing.T) {
	inUse := errors.New("the file is in use")
	for name, failing := range map[string]fileCall{
		"to open it": open, "to look at it": firstStat, "to read it": firstRead, "to find its end": secondRead, "to look at it again": secondStat,
	} {
		t.Run(name, func(t *testing.T) {
			path := stateFileOf(t, saved(1, ""))
			opened := meddle(t, func(opened int, call fileCall) error {
				if opened < 3 && call == failing {
					return &fs.PathError{Op: "x", Path: path, Err: inUse}
				}
				return nil
			})

			servers, err := read(t, path)

			wantSaved(t, servers, err, 1)
			if *opened != 3 {
				t.Errorf("the file was opened %d times; want three times", *opened)
			}
		})
	}
	t.Run("as it is cut off", func(t *testing.T) {
		path := stateFileOf(t, saved(1, "")[:20000])
		meddle(t, func(opened int, call fileCall) error {
			if opened == 3 && call == open {
				fileAt(t, path, saved(1, ""))
			}
			return nil
		})

		servers, err := read(t, path)

		wantSaved(t, servers, err, 1)
	})
}

// Somebody who is told that a file is broken may repair or delete it.
func TestReadMCPServers_AFileThatChangesIsNotCalledBroken(t *testing.T) {
	// cutOff is the file as one read finds it: so long, and saved in that minute.
	// The zero cutOff is one that cannot be opened.
	type cutOff struct{ length, minute int }
	for name, tt := range map[string]struct {
		reads [3]cutOff
		want  stateFileError
	}{
		"longer each time":                       {reads: [3]cutOff{{10000, 1}, {20000, 2}, {30000, 3}}, want: errSaved},
		"longer, at what is the same time":       {reads: [3]cutOff{{10000, 1}, {20000, 1}, {30000, 1}}, want: errSaved},
		"shorter, at what is the same time":      {reads: [3]cutOff{{30000, 1}, {20000, 1}, {10000, 1}}, want: errSaved},
		"as long as before, but later":           {reads: [3]cutOff{{10000, 1}, {10000, 2}, {10000, 3}}, want: errSaved},
		"as long as before, but earlier":         {reads: [3]cutOff{{10000, 3}, {10000, 2}, {10000, 1}}, want: errSaved},
		"changed after the first read alone":     {reads: [3]cutOff{{10000, 1}, {20000, 2}, {20000, 2}}, want: errSaved},
		"changed after the second read alone":    {reads: [3]cutOff{{10000, 1}, {10000, 1}, {20000, 2}}, want: errSaved},
		"changed while it could not be opened":   {reads: [3]cutOff{{10000, 1}, {}, {20000, 2}}, want: errSaved},
		"changed after it could not be opened":   {reads: [3]cutOff{{}, {10000, 1}, {20000, 2}}, want: errSaved},
		"the same each time":                     {reads: [3]cutOff{{10000, 1}, {10000, 1}, {10000, 1}}, want: errCutOff},
		"the same before and after such an open": {reads: [3]cutOff{{10000, 1}, {}, {10000, 1}}, want: errCutOff},
		"the same after two such opens":          {reads: [3]cutOff{{}, {}, {10000, 1}}, want: errCutOff},
	} {
		t.Run(name, func(t *testing.T) {
			path, start := stateFileOf(t, ""), time.Now()
			meddle(t, func(opened int, call fileCall) error {
				if call != open {
					return nil
				}
				found := tt.reads[opened-1]
				if found == (cutOff{}) {
					return &fs.PathError{Op: "open", Path: path, Err: errors.New("the file is in use")}
				}
				fileAt(t, path, saved(1, "")[:found.length])
				setTime(t, path, start.Add(time.Duration(found.minute)*time.Minute))
				return nil
			})

			servers, err := read(t, path)

			if want := "read " + path + ": " + string(tt.want); servers != nil || err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("ReadMCPServers = %d servers, %v; want %s", len(servers), err, want)
			}
		})
	}
}

// smallerFile is an open file that its file system says is as long as info does.
type smallerFile struct {
	openFile
	info fs.FileInfo
}

func (f smallerFile) Stat() (fs.FileInfo, error) { return f.info, nil }

func TestReadMCPServers_HasToFindTheEndOfTheFile(t *testing.T) {
	const front = `{"mcpServers":{}}`
	info, err := os.Stat(stateFileOf(t, front))
	if err != nil {
		t.Fatal(err)
	}
	path := stateFileOf(t, front+"  and more")
	vartest.Set(t, &openStateFile, func(path string) (openFile, error) {
		file, err := os.Open(path)
		return smallerFile{openFile: file, info: info}, err
	})

	servers, err := read(t, path)

	if servers != nil || !errors.Is(err, errSaved) {
		t.Errorf("ReadMCPServers = %v, %v; want that there is more of the file", servers, err)
	}
}

func TestReadMCPServers_StopsWaitingWhenTheCallerDoes(t *testing.T) {
	path := stateFileOf(t, "")
	opened := meddle(t, func(int, fileCall) error { return nil })
	var err error

	wait := waited(t, func(ctx context.Context) {
		ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		_, err = ReadMCPServers(ctx, path)
	})

	if !errors.Is(err, context.DeadlineExceeded) || !strings.HasPrefix(err.Error(), "read "+path+": ") {
		t.Errorf("ReadMCPServers: %v; want that the caller's time is up", err)
	}
	if *opened != 2 || wait != 150*time.Millisecond {
		t.Errorf("read %d times, and waited for %v; want twice, and 150 ms", *opened, wait)
	}
}

func TestReadMCPServers_ClosesTheFileBeforeItLooksIntoIt(t *testing.T) {
	var calls []fileCall
	meddle(t, func(_ int, call fileCall) error {
		calls = append(calls, call)
		return nil
	})
	decode, first := decodeServer, []fileCall(nil)
	vartest.Set(t, &decodeServer, func(from *json.Decoder, server *json.RawMessage) error {
		if first == nil {
			first = slices.Clone(calls)
		}
		return decode(from, server)
	})

	wantServers(t, stateFileOf(t, `{"mcpServers":{"harbor":{}}}`), map[string]string{"harbor": "{}"})

	if want := []fileCall{open, firstStat, firstRead, secondRead, secondStat, closing}; !slices.Equal(first, want) {
		t.Errorf("before the first server was looked at, the calls were %v; want %v", first, want)
	}
}

func TestMCPServer_CannotBePrinted(t *testing.T) {
	servers, err := read(t, stateFileOf(t, string(stateFile(t))))
	if err != nil {
		t.Fatal(err)
	}
	raw := map[string]json.RawMessage{}
	for name, server := range servers {
		raw[name] = configOf(server)
	}
	// The forms are worth something only if they show what is not hidden.
	if shown := printedForms(t, raw, raw["tide"]); !showsSecret(strings.Join(shown, "\n")) {
		t.Error("the JSON itself shows no secret; want that this test can tell")
	}

	for _, shown := range printedForms(t, servers, servers["tide"]) {
		if showsSecret(shown) {
			t.Errorf("printed, a server shows its secret: %s", shown)
		}
	}
	kind := reflect.TypeFor[MCPServer]()
	if count := reflect.PointerTo(kind).NumMethod(); count != 0 || kind.NumField() != 1 || kind.Field(0).IsExported() {
		t.Errorf("an MCPServer has %d methods and the field %v; want none, and one that no other package sees", count, kind.Field(0))
	}
}

// printedForms is how fmt, slog and encoding/json show all, one of its values,
// and what they can be kept in.
func printedForms[T any](t *testing.T, all map[string]T, one T) []string {
	t.Helper()
	type kept struct{ servers map[string]T }
	type exported struct{ Servers map[string]T }
	var forms []string
	for _, value := range []any{
		one, &one, all, &all, []T{one}, [1]T{one}, struct{ server T }{one}, kept{all}, &kept{all}, exported{all}, &exported{all}, []any{one}, map[string]any{"a": kept{all}},
	} {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "% x", "%d", "%o", "%b", "%c", "%U", "%t", "%p"} {
			forms = append(forms, fmt.Sprintf(verb, value))
		}
		var logged bytes.Buffer
		slog.New(slog.NewTextHandler(&logged, nil)).Info("x", "value", value)
		slog.New(slog.NewJSONHandler(&logged, nil)).Info("x", "value", value)
		encoded, err := json.Marshal(value)
		forms = append(forms, logged.String(), string(encoded), fmt.Sprint(err), fmt.Errorf("x: %v", value).Error(), fmt.Sprint(value))
	}
	return forms
}

// showsSecret reports whether shown holds the secret, as text or as numbers.
func showsSecret(shown string) bool {
	shown = strings.ToLower(shown)
	for _, verb := range []string{"%s", "%x", "% x", "%d", "%o", "%b", "%c", "%U"} {
		if strings.Contains(shown, strings.ToLower(strings.Trim(fmt.Sprintf(verb, []byte(secret)), "[]"))) {
			return true
		}
	}
	return false
}

// FuzzReadMCPServers reads whatever a state file can hold, once. That gives the servers
// that a decoder of the whole file finds, or an error that is one of a few
// sentences and a number.
func FuzzReadMCPServers(f *testing.F) {
	for _, seed := range [][]byte{
		stateFile(f),
		{},
		[]byte(`{"mcpServers":{"harbor":{"env":{"A":"s3cret"}}}}`),
		[]byte("\ufeff{\"mcpServers\":{\"\\u0068arbor\":[1.0,-1e999]}} \n"),
		[]byte(`{"mcpServers":{"a":1,"a":2}}`), []byte(`{"mcpServers":{},"mcpServers":{}}`),
		[]byte(`{"mcpServers":{"a":"s3cret`), []byte(`{"mcpServers":{"a":s3cret}}`), []byte(`{"mcpServers":[]}`),
		[]byte(`{"MCPServers":{"a":1},"b":{"mcpServers":{"a":1}}}`), []byte(`{} s3cret`), []byte(`null`),
	} {
		f.Add(seed)
	}
	path := filepath.Join(f.TempDir(), ".claude.json")
	f.Fuzz(func(t *testing.T, content []byte) {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
		servers, err := readStateFile(path, new(fs.FileInfo))
		want, wantErr := decodeWhole(bytes.TrimPrefix(content, []byte("\ufeff")))
		if err == nil {
			if wantErr != nil || !maps.Equal(written(servers), want) {
				t.Errorf("readStateFile = %q; want %q, %v", written(servers), want, wantErr)
			}
			return
		}
		if servers != nil {
			t.Errorf("readStateFile gave %d servers with the error %v", len(servers), err)
		}
		said, found := strings.CutPrefix(err.Error(), "read "+path+": ")
		if !found || !saysNothing.MatchString(said) {
			t.Errorf("readStateFile: %v; want the file, a sentence and a number", err)
		}
		// The decoder of the whole file takes the last of two alike.
		twice := errors.Is(err, errServerTwice) || errors.Is(err, errServersTwice)
		if wantErr == nil && !twice {
			t.Errorf("readStateFile: %v; want %q", err, want)
		}
	})
}

// decodeWhole finds the servers in content by reading all of it at once.
func decodeWhole(content []byte) (map[string]string, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(content, &all); err != nil {
		return nil, err
	}
	if all == nil {
		return nil, errors.New("null")
	}
	value, found := all["mcpServers"]
	if !found {
		return map[string]string{}, nil
	}
	var servers map[string]json.RawMessage
	if err := json.Unmarshal(value, &servers); err != nil {
		return nil, err
	}
	if servers == nil {
		return nil, errors.New("null")
	}
	held := make(map[string]string, len(servers))
	for name, server := range servers {
		held[name] = string(server)
	}
	return held, nil
}

// servers are MCP servers of these names, with a secret in each.
func servers(names ...string) map[string]MCPServer {
	made := map[string]MCPServer{}
	for _, name := range names {
		made[name] = MCPServer{config: func() json.RawMessage { return json.RawMessage(`{"command": "` + secret + `"}`) }}
	}
	return made
}

func TestMissingMCPServers_SkipsExistingAndRefusesUnsafeNames(t *testing.T) {
	long := strings.Repeat("h", 64)
	from := servers(
		"tide", "harbor", "Harbor", "_dock", "7-a", long, // claude takes these
		"there", "there.too", // the account has these
		"", "-harbor", "--scope=project", "old.entry", "harbor api", "härbor", "harbor\n", "\x1b[2Jharbor", "pier\u202e", "a/b", `a"b`, "a&b", "%PATH%", long+"h", long+"\x1b"+long, strings.Repeat("ä", 65),
	)

	missing, refused := MissingMCPServers(from, servers("there", "there.too", "other", "TIDE", "HARBOR"))

	if want := []string{"7-a", "Harbor", "_dock", "harbor", long, "tide"}; !slices.Equal(missing, want) {
		t.Errorf("missing are %q; want %q", missing, want)
	}
	want := []string{
		"", " [2Jharbor", "%PATH%", "--scope=project", "-harbor", "a\"b", "a&b", "a/b", "harbor ", "harbor api", long + "…", long + "…", "härbor", "old.entry", "pier", strings.Repeat("ä", 64) + "…",
	}
	if !slices.Equal(refused, want) {
		t.Errorf("refused are %q; want %q", refused, want)
	}
	if missing, refused := MissingMCPServers(nil, from); missing != nil || refused != nil {
		t.Errorf("an account without servers has %q and %q to copy; want none", missing, refused)
	}
}

func TestPlanMCP_NamesOnly(t *testing.T) {
	steps := PlanMCP(Setup{}, servers("tide", "harbor", "old.entry", "dock"), servers("dock"))

	// Content, or anything else of a server, would make them differ.
	if want := []Step{{Op: CopyMCP, Path: "harbor"}, {Op: CopyMCP, Path: "tide"}}; !reflect.DeepEqual(steps, want) {
		t.Errorf("the steps are %+v; want %+v", steps, want)
	}
	if got, want := lines(steps), []string{"mcp      harbor", "mcp      tide"}; !slices.Equal(got, want) {
		t.Errorf("the steps say %q; want %q", got, want)
	}
	if shown := fmt.Sprintf("%v %+v %#v", steps, steps, steps); strings.Contains(shown, secret) {
		t.Errorf("the steps show the secret: %s", shown)
	}
	if steps := PlanMCP(Setup{}, servers("dock"), servers("dock")); len(steps) != 0 {
		t.Errorf("the steps are %q; want none", lines(steps))
	}
}

func TestApply_LeavesMCPServersToClaude(t *testing.T) {
	applied, err := Apply(t.Context(), PlanMCP(Setup{}, servers("harbor"), nil))

	if want := "MCP server harbor is copied by CopyMCPServers, not by Apply"; err == nil || err.Error() != want || len(applied.Steps) != 0 {
		t.Errorf("Apply = %+v, %v; want no step and %s", applied, err, want)
	}
}

// fakeClaude is a claudecli.InputRunner that notes the names of the servers it
// is asked to add, and answers as answer does.
type fakeClaude struct {
	asked  []string
	answer func(ctx context.Context, name string) error
}

func (f *fakeClaude) RunWithInput(ctx context.Context, _ domain.ConfigDir, input []byte, args ...string) ([]byte, error) {
	f.asked = append(f.asked, args[4])
	return input, f.answer(ctx, args[4])
}

func TestCopyMCPServers_GoesOnPastAFailure(t *testing.T) {
	from := servers("dock", "harbor", "pier", "tide")
	claude := &fakeClaude{answer: func(_ context.Context, name string) error {
		switch name {
		case "dock":
			return fmt.Errorf("%s: %w", secret, claudecli.ErrNotStarted)
		case "pier":
			return errors.New(secret)
		}
		return nil
	}}
	// A step that is not about an MCP server is another's to take.
	steps := append([]Step{{Op: WriteNew, Path: "history"}, {Op: MakeDir, Path: "folder"}}, PlanMCP(Setup{}, from, nil)...)
	// One that no server is there for, as it has gone since.
	steps = append(steps, Step{Op: CopyMCP, Path: "zone"})

	copied, failed, err := CopyMCPServers(context.Background(), steps, from, "/srv/acme/.claude-b", claude)
	if err != nil {
		t.Error(err)
	}

	if want := []string{"harbor", "tide"}; !slices.Equal(copied, want) {
		t.Errorf("copied are %q; want %q", copied, want)
	}
	want := []*claudecli.MCPAddError{
		{Name: "dock", Failure: claudecli.MCPAddNotStarted, Code: -1},
		{Name: "pier", Failure: claudecli.MCPAddUnfinished, Code: -1},
		{Name: "zone", Failure: claudecli.MCPAddNotAsked, Code: -1},
	}
	if !reflect.DeepEqual(failed, want) {
		t.Errorf("failed are %v; want %v", failed, want)
	}
	if want := []string{"dock", "harbor", "pier", "tide"}; !slices.Equal(claude.asked, want) {
		t.Errorf("claude was asked for %q; want %q", claude.asked, want)
	}
}

func TestCopyMCPServers_StopsWhenTheCallerDoes(t *testing.T) {
	from := servers("dock", "harbor", "pier", "tide")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// This claude stops when the context ends that it was given.
	claude := &fakeClaude{answer: func(ctx context.Context, name string) error {
		if name != "harbor" {
			return nil
		}
		cancel()
		return ctx.Err()
	}}

	copied, failed, err := CopyMCPServers(ctx, PlanMCP(Setup{}, from, nil), from, "/srv/acme/.claude-b", claude)
	if err != nil {
		t.Error(err)
	}

	if want := []string{"dock"}; !slices.Equal(copied, want) {
		t.Errorf("copied are %q; want %q", copied, want)
	}
	if want := []*claudecli.MCPAddError{{Name: "harbor", Failure: claudecli.MCPAddUnfinished, Code: -1}}; !reflect.DeepEqual(failed, want) {
		t.Errorf("failed are %v; want %v", failed, want)
	}
	if want := []string{"dock", "harbor"}; !slices.Equal(claude.asked, want) {
		t.Errorf("claude was asked for %q; want %q, and nothing after the end", claude.asked, want)
	}
}

// claude can take minutes, and writes to wherever the account's folder leads.
func TestCopyMCPServers_AddsNoneOnceAFolderLeadsElsewhere(t *testing.T) {
	l := sharingHome(t)
	setup, err := Plan(l, OSFS{}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	from := servers("dock", "harbor", "pier")
	claude := &fakeClaude{answer: func(_ context.Context, name string) error {
		if name == "harbor" {
			moveTo(t, l.Folder, l.Main+"-c")
			linkAt(t, l.Folder, l.Main+"-c")
		}
		return nil
	}}

	copied, failed, err := CopyMCPServers(t.Context(), PlanMCP(setup, from, nil), from, domain.ConfigDir(l.Folder), claude)

	if want := l.Folder + " leads elsewhere than when Loadline looked"; !errors.Is(err, ErrLeadsElsewhere) || err.Error() != want {
		t.Errorf("CopyMCPServers = %v; want %q", err, want)
	}
	if want := []string{"dock", "harbor"}; !slices.Equal(copied, want) || !slices.Equal(claude.asked, want) || len(failed) != 0 {
		t.Errorf("copied are %q, failed %v, and claude was asked for %q; want %q, none and the same", copied, failed, claude.asked, want)
	}
}

// refusedServer is the name of the MCP server that a recordedClaude refuses.
const refusedServer = "reef"

// recordedClaude runs the stand-in for claude, which writes how it was called for
// an MCP server to the file of that name in folder.
type recordedClaude struct {
	claudecli.Exec
	t      *testing.T
	folder string
}

func (r recordedClaude) RunWithInput(ctx context.Context, dir domain.ConfigDir, input []byte, args ...string) ([]byte, error) {
	name, code := args[4], "0"
	if name == refusedServer {
		code = "1"
	}
	r.t.Setenv(callVar, filepath.Join(r.folder, name))
	r.t.Setenv(exitVar, code)
	return r.Exec.RunWithInput(ctx, dir, input, args...)
}

// From the main account's file to a process that stands in for claude: the
// secrets are on its stdin and nowhere else.
func TestCopyMCPServers_HandsTheSecretsOverOnStdinAlone(t *testing.T) {
	l := newHome(t)
	main := filepath.Join(l.Home, ".claude.json")
	account := filepath.Join(l.Folder, ".claude.json")
	content := strings.Replace(string(stateFile(t)), `"harbor": {`, `"reef": { "url": "s3cret-reef" }, "dock": { "url": "s3cret-dock" }, "harbor": {`, 1)
	fileAt(t, main, content)
	fileAt(t, account, `{"primaryApiKey": "s3cret-b", "mcpServers": {"dock": {"url": "s3cret-dock-b"}}}`)
	before := filetest.Tree(t, l.Home)

	exe, err := hermetictest.CopyAsClaude(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	calls, temporary := t.TempDir(), t.TempDir()
	t.Setenv(repeatVar, "1")
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, temporary)
	}
	claude := recordedClaude{
		Exec: claudecli.Exec{Path: exe, DefaultDir: domain.ConfigDir(l.Main), Timeout: claudecli.MCPAddTimeout}, t: t, folder: calls,
	}

	var steps []Step
	var copied, refused []string
	var failed []*claudecli.MCPAddError
	printed := outputtest.Of(t, func() {
		from, err := ReadMCPServers(t.Context(), main)
		if err != nil {
			t.Fatal(err)
		}
		to, err := ReadMCPServers(t.Context(), account)
		if err != nil {
			t.Fatal(err)
		}
		_, refused = MissingMCPServers(from, to)
		steps = PlanMCP(Setup{}, from, to)
		if copied, failed, err = CopyMCPServers(t.Context(), steps, from, domain.ConfigDir(l.Folder), claude); err != nil {
			t.Fatal(err)
		}
	})

	if printed != "" {
		t.Errorf("printed or logged was %q; want nothing", printed)
	}
	if !slices.Equal(copied, []string{"harbor", "tide"}) || !slices.Equal(refused, []string{"old.entry"}) || len(failed) != 1 {
		t.Fatalf("copied are %q, refused %q, failed %v; want harbor and tide, old.entry, and %s", copied, refused, failed, refusedServer)
	}
	if want := "claude exited 1 adding MCP server " + refusedServer; failed[0].Error() != want {
		t.Errorf("the failure is %v; want %s", failed[0], want)
	}
	if shown := fmt.Sprintf("%+v %q %q", steps, copied, refused) + allForms(failed[0]); strings.Contains(shown, secret) {
		t.Errorf("what came back shows a secret: %s", shown)
	}

	for name, stdin := range map[string]string{"harbor": harborSent, "tide": tideSent, refusedServer: `{"url":"s3cret-reef"}`} {
		got := readCall(t, filepath.Join(calls, name))
		if want := []string{"mcp", "add-json", "--scope", "user", name, "-"}; !slices.Equal(got.Args, want) {
			t.Errorf("%s: the arguments are %q; want %q", name, got.Args, want)
		}
		if got.Stdin != stdin {
			t.Errorf("%s: claude read\n%s\nwant\n%s", name, got.Stdin, stdin)
		}
		if !slices.Contains(got.Env, "CLAUDE_CONFIG_DIR="+l.Folder) {
			t.Errorf("%s: claude ran for another account than that in %s", name, l.Folder)
		}
		if strings.Contains(strings.Join(got.Env, "\n"), secret) {
			t.Errorf("%s: a secret is in the environment of claude", name)
		}
	}
	if ran, err := os.ReadDir(calls); err != nil || len(ran) != 3 {
		t.Errorf("claude was run for %d servers, %v; want three", len(ran), err)
	}
	filetest.WantTree(t, l.Home, before)
	filetest.WantTree(t, temporary, map[string]string{".": "a folder"})
}

func TestShownName_KeepsANameOfExactlyTheCap(t *testing.T) {
	atCap := strings.Repeat("a", maxShownName)
	if got := shownName(atCap); got != atCap {
		t.Errorf("shownName(%d runes) = %q; want it unchanged", maxShownName, got)
	}
	overCap := strings.Repeat("a", maxShownName+1)
	if got, want := shownName(overCap), atCap+"…"; got != want {
		t.Errorf("shownName(%d runes) = %q; want %q", maxShownName+1, got, want)
	}
}
