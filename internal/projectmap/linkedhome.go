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
	// A link that leads to a folder above it is in that folder too, so a path
	// can go through it more than once. Each time makes the path shorter.
	through := len(h.named.names) > len(h.physical.names)
	for path.in(h.named) && (through || !path.in(h.physical)) {
		path = path.moved(h.named, h.physical)
	}
	if !path.in(h.physical) {
		return []segments{path}
	}
	return []segments{path, path.moved(h.physical, h.named)}
}

// in reports whether the path s is folder or one below it.
func (s segments) in(folder segments) bool {
	return s.root == folder.root && len(s.names) >= len(folder.names) &&
		slices.Equal(s.names[:len(folder.names)], folder.names)
}

// moved returns s, which is in the folder from, as the same path in the folder
// to.
func (s segments) moved(from, to segments) segments {
	return segments{root: to.root, names: slices.Concat(to.names, s.names[len(from.names):])}
}
