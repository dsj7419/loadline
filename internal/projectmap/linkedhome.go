package projectmap

import "slices"

// linkedHome is a home directory that is a link: the path it goes by, and the
// one the link leads to. Without one it is nil.
type linkedHome struct {
	named, physical segments
}

// WithLinkedHome returns a Map of the same entries for a user whose home
// directory, at the absolute path named, is a link to physical. A folder in it
// has two paths, one below each, and belongs to an entry whose pattern matches
// either. Both paths get the same answer: the literal characters of a pattern
// that begins with one of the two count as if it began with named, so the entry
// that wins does not depend on the path asked about, nor on the one it was
// written with. If the two are one path, nothing changes.
func (m *Map) WithLinkedHome(named, physical string) *Map {
	home := linkedHome{named: split(named), physical: split(physical)}
	if m == nil || home.named.String() == home.physical.String() {
		return m
	}
	rules := slices.Clone(m.rules)
	sortRules(rules, &home)
	return &Map{entries: m.entries, rules: rules, home: &home}
}

// literals counts the literal characters of pattern, as if it began with the
// path the home directory goes by if it begins with either.
func (h *linkedHome) literals(pattern segments) int {
	paths := h.pathsOf(pattern)
	return paths[len(paths)-1].literals()
}

// pathsOf returns the paths of the folder at path: both, if it is in the home
// directory, the one that directory goes by last, and otherwise path alone.
func (h *linkedHome) pathsOf(path segments) []segments {
	if h == nil {
		return []segments{path}
	}
	var below []string // the names of path below the home directory
	switch {
	case path.in(h.named):
		below = path.names[len(h.named.names):]
		if h.named.in(h.physical) {
			// The link leads to a folder above it, so it is in that folder too,
			// and a path can go through it again and again.
			link := segments{names: h.named.names[len(h.physical.names):]}
			for (segments{names: below}).in(link) {
				below = below[len(link.names):]
			}
		}
	case path.in(h.physical):
		below = path.names[len(h.physical.names):]
	default:
		return []segments{path}
	}
	return []segments{h.physical.with(below), h.named.with(below)}
}

// in reports whether the path s is folder or one below it.
func (s segments) in(folder segments) bool {
	return s.root == folder.root && len(s.names) >= len(folder.names) &&
		slices.Equal(s.names[:len(folder.names)], folder.names)
}

// with returns the path of what has the names below in the folder s.
func (s segments) with(below []string) segments {
	return segments{root: s.root, names: slices.Concat(s.names, below)}
}
