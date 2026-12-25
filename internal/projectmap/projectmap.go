// Package projectmap says which account a folder belongs to, by the patterns
// the user assigned to accounts.
package projectmap

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/dsj7419/loadline/internal/domain"
)

// Why New refuses a pattern.
var (
	ErrEmptyPattern        = errors.New("the pattern is empty")
	ErrPatternTooLong      = fmt.Errorf("the pattern is longer than %d characters", maxPatternRunes)
	ErrControlCharacter    = errors.New("the pattern holds a control character")
	ErrDotSegment          = errors.New("the pattern has a . or .. segment")
	ErrDoubleStarInSegment = errors.New("the pattern has ** beside other characters in a segment")
	ErrDuplicatePattern    = errors.New("the pattern matches the same folders as an earlier one")
)

// EntryError is the first entry New refuses, and why.
type EntryError struct {
	// Index is the entry's place in the list New was given, from 0.
	Index int
	// Err is one of this package's errors.
	Err error
}

func (e *EntryError) Error() string { return fmt.Sprintf("entry %d: %v", e.Index, e.Err) }

func (e *EntryError) Unwrap() error { return e.Err }

// Entry assigns the folders that match a pattern, and every folder below
// them, to an account.
//
// In a pattern, * stands for any characters within one segment, none among
// them, ? for one character, and ** as a segment of its own for any number of
// segments, none among them. Nothing else is special.
type Entry struct {
	// Path is the pattern as the user wrote it, for display.
	Path string
	// Pattern is Path with a leading ~ replaced by the home directory, and
	// otherwise unchanged: New refuses the . and .. segments in it, which
	// cleaning it would hide.
	Pattern string
	// Account is the key of the account's config dir.
	Account domain.ConfigDir
}

// Match is the entry that decides which account a folder belongs to.
type Match struct {
	// Path is the entry's pattern as the user wrote it.
	Path string
	// Account is the key of the account's config dir.
	Account domain.ConfigDir
}

// Map assigns folders to accounts. A nil Map assigns none.
type Map struct {
	entries []Entry // in the order given
	rules   []rule  // the one that wins first
	home    *linkedHome
}

// rule is an entry made ready to match.
type rule struct {
	match   Match
	pattern segments
	place   int // the entry's, in the order given
}

// New returns the Map of entries, or an *EntryError for the first entry it
// refuses. A relative pattern is no error here, but it matches nothing, so
// callers check for one themselves.
func New(entries []Entry) (*Map, error) {
	rules := make([]rule, 0, len(entries))
	listed := make(map[string]bool, len(entries))
	for i, entry := range entries {
		pattern, err := parsePattern(entry.Pattern)
		if err != nil {
			return nil, &EntryError{Index: i, Err: err}
		}
		if listed[pattern.String()] {
			return nil, &EntryError{Index: i, Err: ErrDuplicatePattern}
		}
		listed[pattern.String()] = true
		if filepath.IsAbs(entry.Pattern) {
			rules = append(rules, rule{match: Match{Path: entry.Path, Account: entry.Account}, pattern: pattern, place: i})
		}
	}
	sortRules(rules, nil)
	return &Map{entries: slices.Clone(entries), rules: rules}, nil
}

// sortRules puts the rule that wins first: the one whose pattern has the most
// literal characters, counted as home does, and of those with as many, the one
// listed first.
func sortRules(rules []rule, home *linkedHome) {
	slices.SortFunc(rules, func(a, b rule) int {
		return cmp.Or(cmp.Compare(home.literals(b.pattern), home.literals(a.pattern)), cmp.Compare(a.place, b.place))
	})
}

// Resolve returns the entry that dir belongs to, and whether there is one: of
// the entries whose pattern matches dir or a folder above it, the one with the
// most literal characters, and of those with as many, the one listed first. A
// relative or an empty dir belongs to none.
//
// It compares names and nothing else. It does not touch the file system, so
// it takes a dir that does not exist, and it follows no link: a folder that
// can be reached by two paths may belong to two accounts, and callers choose
// which path to ask about, as filepath.Abs writes it. A home directory that
// WithLinkedHome was told of is the one exception. Letter case and the kind of
// separator are ignored on Windows alone, as pathkey.Key ignores them.
//
// Its cost for each entry grows with the length of the pattern times that of
// dir at the most, whatever they hold, and once more for a second path.
func (m *Map) Resolve(dir string) (Match, bool) {
	match, found, _ := m.resolve(dir)
	return match, found
}

// ResolveFirst returns what Resolve does for the first of dirs that belongs to
// an entry. It is for a folder that has more than one path, as one reached
// through a link has: the path given first counts most, and an empty one, for
// a path that could not be found out, does not count.
func (m *Map) ResolveFirst(dirs ...string) (Match, bool) {
	for _, dir := range dirs {
		if match, found := m.Resolve(dir); found {
			return match, true
		}
	}
	return Match{}, false
}

// resolve is Resolve, and counts the steps taken, so that tests can hold its
// cost to a limit without a clock.
func (m *Map) resolve(dir string) (match Match, found bool, steps int) {
	// The key of an empty dir would be a folder named ".".
	if m == nil || !filepath.IsAbs(dir) {
		return Match{}, false, 0
	}
	paths := m.home.pathsOf(split(dir))
	for _, r := range m.rules {
		for _, path := range paths {
			covered, taken := r.pattern.covers(path)
			steps += taken
			if covered {
				return r.match, true, steps
			}
		}
	}
	return Match{}, false, steps
}

// Patterns returns the patterns assigned to account, as the user wrote them
// and in the order New was given them.
func (m *Map) Patterns(account domain.ConfigDir) []string {
	if m == nil {
		return nil
	}
	var paths []string
	for _, entry := range m.entries {
		if entry.Account == account {
			paths = append(paths, entry.Path)
		}
	}
	return paths
}
