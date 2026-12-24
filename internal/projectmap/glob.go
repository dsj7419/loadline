package projectmap

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/pathkey"
)

const (
	// maxPatternRunes is the longest pattern parsePattern takes.
	maxPatternRunes = 1024
	// anySegments is the pattern segment that matches any number of segments.
	anySegments = "**"

	separator = string(filepath.Separator)
)

// segments is the key of a path or a pattern, split at its separators. The
// separators at its start are kept apart as its root, so that \\*\shared, a
// share on any server, does not match D:\shared. Every other separator only
// stands between two names. The key of a drive or of a share can end in one,
// which here makes no difference.
type segments struct {
	root  string
	names []string
}

func split(path string) segments {
	key := pathkey.Key(path)
	below := strings.TrimLeft(key, separator)
	return segments{
		root:  strings.TrimSuffix(key, below),
		names: strings.FieldsFunc(below, func(r rune) bool { return r == filepath.Separator }),
	}
}

// parsePattern splits pattern, without the ** segments that add nothing: one
// that follows another, and one at the end, as a pattern also matches every
// folder below those it names.
func parsePattern(pattern string) (segments, error) {
	switch {
	case pattern == "":
		return segments{}, ErrEmptyPattern
	case utf8.RuneCountInString(pattern) > maxPatternRunes:
		return segments{}, ErrPatternTooLong
	case strings.ContainsFunc(pattern, unicode.IsControl):
		return segments{}, ErrControlCharacter
	}
	// The key is clean, so . and .. have to be looked for before it is made.
	for name := range strings.FieldsFuncSeq(pattern, isSeparator) {
		switch {
		case name == "." || name == "..":
			return segments{}, ErrDotSegment
		case name != anySegments && strings.Contains(name, anySegments):
			return segments{}, ErrDoubleStarInSegment
		}
	}

	parsed := split(pattern)
	parsed.names = slices.CompactFunc(parsed.names, func(a, b string) bool { return a == anySegments && b == anySegments })
	if last := len(parsed.names) - 1; last >= 0 && parsed.names[last] == anySegments {
		parsed.names = parsed.names[:last]
	}
	return parsed, nil
}

// isSeparator reports whether r separates the segments of a path as the user
// may write it, which on Windows either slash does.
func isSeparator(r rune) bool { return r == '/' || r == filepath.Separator }

// String returns the one spelling of s.
func (s segments) String() string { return s.root + strings.Join(s.names, separator) }

// literals counts the characters of a pattern that are no wildcards, to
// compare it with another that matches the same folder and so has the same
// root, which is left out. Each name counts with a separator after it, so that
// D:/* has more than D:/, as D:/work/* has more than D:/work.
func (s segments) literals() int {
	count := 0
	for _, name := range s.names {
		count += utf8.RuneCountInString(name) - strings.Count(name, "*") - strings.Count(name, "?") + 1
	}
	return count
}

// covers reports whether the pattern s matches path or a folder above it, and
// the steps that took: at most one for each pair of a character of the
// pattern and one of path, the end of a segment counted as a character.
func (s segments) covers(path segments) (covered bool, steps int) {
	if s.root != path.root {
		return false, 0
	}
	// reached[i] says whether the pattern's names read so far match the first
	// i names of path.
	reached := make([]bool, len(path.names)+1)
	reached[0] = true
	for _, pattern := range s.names {
		if pattern == anySegments {
			for i := range path.names {
				steps++
				reached[i+1] = reached[i+1] || reached[i]
			}
			continue
		}
		// From the end, because reached[i] must still be as the pattern's
		// name before this one left it.
		for i, name := range slices.Backward(path.names) {
			steps++
			matched := false
			if reached[i] {
				var taken int
				matched, taken = matchName(pattern, name)
				steps += taken
			}
			reached[i+1] = matched
		}
		reached[0] = false
	}
	return slices.Contains(reached, true), steps
}

// matchName reports whether pattern, one segment other than **, matches the
// whole of name, and the steps that took. When the characters after a * do
// not match, it lets that * take one more and tries again. It never goes back
// to a * before it, as whatever more that one could take, the last can take
// too. So it compares no two characters twice.
func matchName(pattern, name string) (matched bool, steps int) {
	var (
		starred   bool   // whether pattern had a * so far
		afterStar string // what follows the last * in pattern
		untaken   string // what that * leaves of name
	)
	for name != "" {
		steps++
		char := firstChar(name)
		switch want := firstChar(pattern); want {
		case "*":
			pattern = pattern[len(want):]
			starred, afterStar, untaken = true, pattern, name
		case "?", char:
			pattern, name = pattern[len(want):], name[len(char):]
		default:
			if !starred {
				return false, steps
			}
			untaken = untaken[len(firstChar(untaken)):]
			pattern, name = afterStar, untaken
		}
	}
	return strings.Trim(pattern, "*") == "", steps
}

// firstChar returns the first character of s, or its first byte when that
// begins none, so that names that are not valid UTF-8 are told apart.
func firstChar(s string) string {
	_, size := utf8.DecodeRuneInString(s)
	return s[:size]
}
