package protocol_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/protocol"
)

// scan reads data as the tool_input of a hook and returns the five members the
// nested scan keeps.
func scan(t *testing.T, data string) protocol.ToolInput {
	t.Helper()
	in, err := protocol.ScanToolInput([]byte(data))
	if err != nil {
		t.Fatalf("ScanToolInput(%q): %v", data, err)
	}
	return in
}

func TestToolInputScan_KeepsTheFiveMembers(t *testing.T) {
	got := scan(t, `{"file_path":"a.go","notebook_path":"b.ipynb","path":"src","command":"git push","url":"https://x","content":"dropped"}`)

	want := protocol.ToolInput{FilePath: "a.go", NotebookPath: "b.ipynb", Path: "src", Command: "git push", URL: "https://x"}
	if got != want {
		t.Errorf("scan = %+v, want %+v", got, want)
	}
}

func TestToolInputScan_IgnoresEveryOtherMember(t *testing.T) {
	got := scan(t, `{"content":"big","prompt":"secret","tool_response":{"output":"x"},"nested":[1,2,3]}`)

	if got != (protocol.ToolInput{}) {
		t.Errorf("scan = %+v, want nothing kept", got)
	}
}

// As in encoding/json, the last occurrence of a key wins, in any letter case.
func TestToolInputScan_LastDuplicateWins(t *testing.T) {
	for name, tc := range map[string]struct {
		data string
		want protocol.ToolInput
	}{
		"same key":         {`{"file_path":"a","file_path":"b"}`, protocol.ToolInput{FilePath: "b"}},
		"letter case":      {`{"path":"a","PATH":"b"}`, protocol.ToolInput{Path: "b"}},
		"a later nonempty": {`{"command":"first","command":"second"}`, protocol.ToolInput{Command: "second"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := scan(t, tc.data); got != tc.want {
				t.Errorf("scan(%q) = %+v, want %+v", tc.data, got, tc.want)
			}
		})
	}
}

// A key written with escapes is the key it decodes to.
func TestToolInputScan_DecodesEscapedKeys(t *testing.T) {
	bs := string([]byte{'\\', 'u'})
	if got := scan(t, `{"file`+bs+`005fpath":"x"}`); got != (protocol.ToolInput{FilePath: "x"}) {
		t.Errorf("scan = %+v, want file_path x", got)
	}
}

// A member of the wrong type contributes nothing, and does not clear a string
// an earlier or later occurrence set, exactly as encoding/json leaves a field.
func TestToolInputScan_WrongTypeGivesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		data string
		want protocol.ToolInput
	}{
		"a number":           {`{"file_path":123}`, protocol.ToolInput{}},
		"an object":          {`{"command":{"x":1}}`, protocol.ToolInput{}},
		"an array":           {`{"path":[1,2]}`, protocol.ToolInput{}},
		"a boolean":          {`{"url":true}`, protocol.ToolInput{}},
		"null":               {`{"file_path":null}`, protocol.ToolInput{}},
		"a trailing mistype": {`{"file_path":"keep","file_path":5}`, protocol.ToolInput{FilePath: "keep"}},
		"a leading mistype":  {`{"file_path":5,"file_path":"keep"}`, protocol.ToolInput{FilePath: "keep"}},
		"a trailing null":    {`{"command":"keep","command":null}`, protocol.ToolInput{Command: "keep"}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := scan(t, tc.data); got != tc.want {
				t.Errorf("scan(%q) = %+v, want %+v", tc.data, got, tc.want)
			}
		})
	}
}

// A tool_input that is not an object gives no target and no error.
func TestToolInputScan_NotAnObjectGivesNothing(t *testing.T) {
	for _, data := range []string{`"a string"`, `42`, `[1,2,3]`, `null`, `true`} {
		if got := scan(t, data); got != (protocol.ToolInput{}) {
			t.Errorf("scan(%q) = %+v, want nothing kept", data, got)
		}
	}
}

// A 2 MiB member between two kept ones is passed over, and the kept ones on
// either side of it survive.
func TestToolInputScan_KeepsMembersAroundALargeOne(t *testing.T) {
	big := strings.Repeat("x", 2<<20)
	data := `{"file_path":"before.go","content":"` + big + `","command":"after"}`

	got := scan(t, data)

	if got != (protocol.ToolInput{FilePath: "before.go", Command: "after"}) {
		t.Errorf("scan kept %+v, want the members on either side of the large one", got)
	}
}

// A kept member longer than a field may be reads as empty, so it gives no
// target; one exactly at the limit is kept.
func TestToolInputScan_DropsAMemberTooLongForAField(t *testing.T) {
	const maxField = 4 << 10
	atLimit := strings.Repeat("v", maxField)
	overLimit := strings.Repeat("v", maxField+1)

	if got := scan(t, `{"file_path":"`+atLimit+`"}`); got.FilePath != atLimit {
		t.Errorf("a 4 KiB member was not kept: %d bytes", len(got.FilePath))
	}
	if got := scan(t, `{"file_path":"`+overLimit+`"}`); got.FilePath != "" {
		t.Errorf("a member over 4 KiB was kept: %d bytes", len(got.FilePath))
	}
}

func TestToolInputScan_MalformedIsAnError(t *testing.T) {
	for _, data := range []string{
		`{"file_path":}`, `{"file_path" "x"}`, `{"file_path":"x",}`, `{"file_path":"unterminated`,
		`{"a":[1,2}`, `{`, `{"file_path":"x" "command":"y"}`,
	} {
		if in, err := protocol.ScanToolInput([]byte(data)); err == nil || in != (protocol.ToolInput{}) {
			t.Errorf("ScanToolInput(%q) = %+v, %v; want an error and nothing kept", data, in, err)
		}
	}
}

// scanKeys are the member keys the generator draws from: the five the scan
// keeps, their letter-case and escaped variants, and some it must pass over.
var scanKeys = []string{
	"file_path", "notebook_path", "path", "command", "url",
	"File_Path", "URL", "PATH", "Command",
	string([]byte("file")) + string([]byte{'\\', 'u'}) + "005fpath",
	"content", "other", "cwd", "prompt",
}

// genToolInput builds a valid JSON object from seed, drawing its members from
// scanKeys with short values of each JSON type, so the scan and encoding/json
// can be compared on the same input.
func genToolInput(seed []byte) []byte {
	var b strings.Builder
	i := 0
	next := func() int {
		if i >= len(seed) {
			return 0
		}
		v := int(seed[i])
		i++
		return v
	}
	b.WriteByte('{')
	for m := next() % 6; m > 0; m-- {
		if b.Len() > 1 {
			b.WriteByte(',')
		}
		b.WriteByte('"')
		b.WriteString(scanKeys[next()%len(scanKeys)])
		b.WriteString(`":`)
		writeGenValue(&b, next)
	}
	b.WriteByte('}')
	return []byte(b.String())
}

const genAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/.-_"

func writeGenValue(b *strings.Builder, next func() int) {
	switch next() % 7 {
	case 0, 1:
		b.WriteByte('"')
		for n := next() % 8; n > 0; n-- {
			b.WriteByte(genAlphabet[next()%len(genAlphabet)])
		}
		b.WriteByte('"')
	case 2:
		b.WriteString("123")
	case 3:
		b.WriteString("true")
	case 4:
		b.WriteString("null")
	case 5:
		b.WriteString("[1,2]")
	default:
		b.WriteString(`{"x":1}`)
	}
}

// ignoreType drops the error encoding/json reports for a field of the wrong
// type, as the scan does.
func ignoreType(err error) error {
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) && typeErr.Field != "" {
		return nil
	}
	return err
}

// assertScanAgrees checks that the nested scan returns exactly what
// encoding/json decodes into a ToolInput from the same object.
func assertScanAgrees(t *testing.T, obj []byte) {
	t.Helper()
	got, err := protocol.ScanToolInput(obj)
	if err != nil {
		t.Fatalf("ScanToolInput(%q): %v", obj, err)
	}
	var want protocol.ToolInput
	if err := ignoreType(json.Unmarshal(obj, &want)); err != nil {
		t.Fatalf("Unmarshal(%q): %v", obj, err)
	}
	if got != want {
		t.Fatalf("scan(%q) = %+v, encoding/json = %+v", obj, got, want)
	}
}

func TestToolInputScan_AgreesWithEncodingJSON(t *testing.T) {
	for seed := 0; seed < 4000; seed++ {
		assertScanAgrees(t, genToolInput([]byte{byte(seed), byte(seed >> 8), byte(seed >> 4), byte(seed >> 2), byte(seed * 7), byte(seed * 13)}))
	}
}

func FuzzToolInputScan(f *testing.F) {
	for _, seed := range [][]byte{{}, {1}, {2, 0, 0}, {3, 0, 0, 1, 1}, {5, 8, 5, 8, 1, 2}} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, seed []byte) {
		assertScanAgrees(t, genToolInput(seed))
	})
}
