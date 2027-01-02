package jsonedit_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

// The reasons name no kind of file and no program that reads it, as only the
// caller knows them, and each stands alone, for the caller to lead into.
func TestParse_GivesTheReasonAlone(t *testing.T) {
	for data, want := range map[string]string{
		`{"model": `: "it is not valid JSON",
		`[]`:         "it must hold a JSON object",
		`{"x": ` + strings.Repeat("[", 512) + strings.Repeat("]", 512) + `}`: "it nests more than 512 levels deep",
		`{"a": 1, "a": 2}`:                 `the top level has the key "a" more than once`,
		`{"a": [{"b": {"c": 1, "c": 2}}]}`: `a[0].b has the key "c" more than once`,
	} {
		doc, err := jsonedit.Parse([]byte(data))

		if doc != nil || !errors.Is(err, jsonedit.ErrInvalid) || err.Error() != want {
			t.Errorf("Parse(%.40s) = %v, %v; want no document and the ErrInvalid %q", data, doc, err, want)
		}
	}
}

// An escape is another spelling of the same key.
func TestParse_NamesAKeyGivenTwice(t *testing.T) {
	for data, want := range map[string]jsonedit.DuplicateKeyError{
		`{"a": [{"b": {"c": 1, "c": 2}}]}`: {Path: "a[0].b", Key: "c"},
		`{"env": 1, "\u0065nv": 2}`:        {Key: "env"},
		`{"a": [{"\u0062": 1, "b": 2}]}`:   {Path: "a[0]", Key: "b"},
	} {
		_, err := jsonedit.Parse([]byte(data))

		if got, ok := errors.AsType[*jsonedit.DuplicateKeyError](err); !ok || *got != want {
			t.Errorf("Parse(%s) err = %#v, want %#v", data, err, want)
		}
	}
}
