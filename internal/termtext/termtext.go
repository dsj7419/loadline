// Package termtext shows text that came from outside Loadline, such as what
// another process answered on its port or a name another program registered,
// on a terminal as text.
package termtext

import (
	"errors"
	"strconv"
	"strings"
	"unicode"
)

// ActsOnLine reports whether r would act on the terminal it is printed on, or
// change how the line around it reads, rather than show as a character of its
// own: a control character, a format character, such as a right-to-left
// override or a zero-width space, and a line or a paragraph separator.
func ActsOnLine(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
}

// Escape returns text with each character that acts on the line, as
// ActsOnLine tells, written as Go escapes it in a string literal (\x1b, \r,
// \u202e). Every other character, a letter of any script among them, is left
// as it is.
func Escape(text string) string {
	var shown strings.Builder
	for _, r := range text {
		if !ActsOnLine(r) {
			shown.WriteRune(r)
			continue
		}
		quoted := strconv.QuoteRune(r)
		shown.WriteString(quoted[1 : len(quoted)-1])
	}
	return shown.String()
}

// Cell returns s as text for one line or one cell of a table, without the
// characters that act on the line, as ActsOnLine tells: a control character
// and a line or a paragraph separator, which may stand between two words,
// become a space, and a format character, which takes no room, is dropped. The
// two zero-width joiners stay: they change only the characters beside them,
// and an emoji of several or an ordinary word in Persian is not itself without
// them.
func Cell(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\u200c' || r == '\u200d' || !ActsOnLine(r):
			return r
		case unicode.Is(unicode.Cf, r):
			return -1
		default:
			return ' '
		}
	}, s)
}

// Error returns the text of err as Cell does, but each of several joined errors
// stays on a line of its own. A line break in a name is no such line: it
// becomes a space.
func Error(err error) string {
	var shown strings.Builder
	rest := err.Error()
	for _, part := range wrapped(err) {
		before, after, found := strings.Cut(rest, part.Error())
		if !found {
			continue
		}
		if before != "\n" {
			before = Cell(before)
		}
		shown.WriteString(before)
		shown.WriteString(Error(part))
		rest = after
	}
	return shown.String() + Cell(rest)
}

// wrapped returns the errors that err wraps itself.
func wrapped(err error) []error {
	if several, ok := err.(interface{ Unwrap() []error }); ok {
		return several.Unwrap()
	}
	if one := errors.Unwrap(err); one != nil {
		return []error{one}
	}
	return nil
}
