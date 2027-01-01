package termtext_test

import (
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/dsj7419/loadline/internal/termtext"
)

func TestEscape(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
	}{
		{name: "plain text", text: "0.1.1-rc.1+build 7", want: "0.1.1-rc.1+build 7"},
		{name: "letters of any script", text: "Zoë 東京 Ünïcödé", want: "Zoë 東京 Ünïcödé"},
		{name: "an escape sequence", text: "9.9\x1b]0;title\a\x1b[2K", want: `9.9\x1b]0;title\a\x1b[2K`},
		{name: "line breaks and a tab", text: "a\r\nb\tc", want: `a\r\nb\tc`},
		{name: "delete", text: "a\x7fb", want: `a\x7fb`},
		{name: "a C1 control", text: "a\u009b31m", want: `a\u009b31m`},
		{name: "a right-to-left override", text: "a\u202eb", want: `a\u202eb`},
		{name: "a zero-width space", text: "a\u200bb", want: `a\u200bb`},
		{name: "a byte order mark", text: "\ufeffa", want: `\ufeffa`},
		{name: "a line separator", text: "a\u2028b", want: `a\u2028b`},
		{name: "a paragraph separator", text: "a\u2029b", want: `a\u2029b`},
		{name: "nothing", text: "", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := termtext.Escape(tc.text); got != tc.want {
				t.Errorf("Escape(%q) = %q, want %q", tc.text, got, tc.want)
			}
		})
	}
}

func TestCell(t *testing.T) {
	for _, tc := range []struct {
		name, text, want string
	}{
		{name: "letters of any script", text: "Zoë 東京 Ünïcödé", want: "Zoë 東京 Ünïcödé"},
		{name: "a no-break space", text: "a\u00a0b", want: "a\u00a0b"},
		{name: "an escape sequence", text: "a\x1b[2Kb", want: "a [2Kb"},
		{name: "line breaks and a tab", text: "a\r\nb\tc", want: "a  b c"},
		{name: "a C1 control", text: "a\u0085b", want: "a b"},
		{name: "a line separator", text: "a\u2028b", want: "a b"},
		{name: "a paragraph separator", text: "a\u2029b", want: "a b"},
		{name: "a right-to-left override", text: "a\u202eb", want: "ab"},
		{name: "a zero-width space", text: "a\u200bb", want: "ab"},
		{name: "a joined emoji", text: "\U0001f468\u200d\U0001f469", want: "\U0001f468\u200d\U0001f469"},
		{name: "a word with a non-joiner", text: "\u0645\u06cc\u200c\u062e", want: "\u0645\u06cc\u200c\u062e"},
		{name: "nothing", text: "", want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := termtext.Cell(tc.text); got != tc.want {
				t.Errorf("Cell(%+q) = %+q, want %+q", tc.text, got, tc.want)
			}
		})
	}
}

func TestError(t *testing.T) {
	open := func(name string) error { return &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission} }
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{name: "plain text", err: errors.New("no such account"), want: "no such account"},
		{name: "a name in the text", err: errors.New("a\u202eb\nc is missing"), want: "ab c is missing"},
		{name: "a name in an error it wraps", err: fmt.Errorf("read: %w; try again", open("a\u202eb\nc")), want: "read: open ab c: permission denied; try again"},
		{name: "a name beside an error it wraps", err: fmt.Errorf("a\u2028b: %w: c\nd", open("e")), want: "a b: open e: permission denied: c d"},
		{
			name: "several errors",
			err:  fmt.Errorf("install: %w; try again", errors.Join(open("a\nb"), errors.Join(open("c\u202ed"), errors.New("e\rf")), open("g"))),
			want: "install: open a b: permission denied\nopen cd: permission denied\ne f\nopen g: permission denied; try again",
		},
		{name: "two errors in a sentence", err: fmt.Errorf("%w, and then %w", open("a\nb"), open("c\nd")), want: "open a b: permission denied, and then open c d: permission denied"},
		{name: "an error it does not show", err: hiding{open("a\nb")}, want: "it failed for c d"},
		{name: "a line break for a name", err: open("\n"), want: "open  : permission denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := termtext.Error(tc.err); got != tc.want {
				t.Errorf("Error(%q) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}

// hiding wraps an error and says something else.
type hiding struct{ err error }

func (hiding) Error() string   { return "it failed for c\nd" }
func (h hiding) Unwrap() error { return h.err }

// Every character of the four categories acts on the line. Escape shows each,
// and Cell leaves none but the two joiners.
func TestActsOnLine_EveryCharacterOfItsCategories(t *testing.T) {
	const joiners = "\u200c\u200d"
	for _, category := range []struct {
		name  string
		table *unicode.RangeTable
		cell  string
	}{
		{name: "Cc", table: unicode.Cc, cell: "a b"},
		{name: "Cf", table: unicode.Cf, cell: "ab"},
		{name: "Zl", table: unicode.Zl, cell: "a b"},
		{name: "Zp", table: unicode.Zp, cell: "a b"},
	} {
		t.Run(category.name, func(t *testing.T) {
			seen := 0
			for r := rune(0); r <= unicode.MaxRune; r++ {
				if !unicode.Is(category.table, r) {
					continue
				}
				seen++
				text, cell := "a"+string(r)+"b", category.cell
				if strings.ContainsRune(joiners, r) {
					cell = text
				}
				if !termtext.ActsOnLine(r) {
					t.Errorf("ActsOnLine(%U) = false, want true", r)
				}
				escaped := "a" + strings.Trim(strconv.QuoteRune(r), "'") + "b"
				if got := termtext.Escape(text); got != escaped {
					t.Errorf("Escape(%+q) = %+q, want %+q", text, got, escaped)
				}
				if got := termtext.Cell(text); got != cell {
					t.Errorf("Cell(%+q) = %+q, want %+q", text, got, cell)
				}
			}
			if seen == 0 {
				t.Error("the category holds no character")
			}
		})
	}
}

func TestActsOnLine_LeavesOrdinaryCharacters(t *testing.T) {
	for _, r := range "aZ0 -\"\\é東\u00a0\u2003\u0301\ufffd\U0001f468" {
		if termtext.ActsOnLine(r) {
			t.Errorf("ActsOnLine(%U) = true, want false", r)
		}
		if text := string(r); termtext.Escape(text) != text || termtext.Cell(text) != text {
			t.Errorf("Escape(%+q) = %+q and Cell = %+q, want both as it is", text, termtext.Escape(text), termtext.Cell(text))
		}
	}
}
