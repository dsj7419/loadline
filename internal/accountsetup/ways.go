package accountsetup

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/pathkey"
)

// mostLinks is more than any system follows for one path.
const mostLinks = 64

// way is how the system comes from a link to what that leads to.
type way struct {
	from string
	// places are the files, folders and links that it comes by, in order, from
	// the root of the volume that from is on.
	places []place
	// to is where the way ends, with no link in it. That need not exist.
	to string
}

// place is on a way. Its path has no link before the last name.
type place struct {
	path string
	id   fsperm.FileID
}

// wayFrom follows the path from one link at a time, as where it ends does not
// tell through whose folder it goes. A way that leads nowhere is no error. With
// an error, the way is known as far as to its last place.
func wayFrom(fsys FS, from string) (way, error) {
	w := way{from: from}
	at, names := w.enter(fsys, from)
	for links := 0; len(names) > 0; {
		name := names[0]
		names = names[1:]
		switch name {
		case ".":
			continue
		case "..":
			at = filepath.Dir(at)
			continue
		}
		path := filepath.Join(at, name)
		entry, err := fsys.Inspect(path)
		if err == nil {
			w.places = append(w.places, place{path: path, id: entry.ID})
		}
		target := ""
		if err == nil && entry.Reparse == fsperm.NameSurrogate {
			if links++; links > mostLinks {
				err = errors.New("the links lead in a circle")
			} else {
				target, err = fsys.Target(path)
			}
		}
		if err != nil {
			w.to = filepath.Join(append([]string{path}, names...)...)
			if errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
			return w, err
		}
		if target == "" {
			at = path
			continue
		}
		var led []string
		at, led = w.enter(fsys, target)
		names = append(led, names...)
	}
	w.to = at
	return w, nil
}

// enter goes to the root of the volume that path is on, and returns that and the
// names after it. A root that cannot be looked at is left out: no folder is then
// known to be that root either.
func (w *way) enter(fsys FS, path string) (root string, names []string) {
	root, names = rootAndNames(path)
	if entry, err := fsys.Inspect(root); err == nil {
		w.places = append(w.places, place{path: root, id: entry.ID})
	}
	return root, names
}

// rootAndNames parts path, which is absolute, into the root of its volume and
// the names after that.
func rootAndNames(path string) (root string, names []string) {
	volume := filepath.VolumeName(path)
	names = strings.FieldsFunc(path[len(volume):], pathkey.IsSeparator)
	return volume + string(filepath.Separator), names
}

// passes reports whether the way goes through what has id.
func (w way) passes(id fsperm.FileID) bool {
	return slices.ContainsFunc(w.places, func(p place) bool { return p.id == id })
}

// into says where the way leads in the folder id, which name is a path of, and
// from there on where it leaves that again. It returns false for a way that does
// not come by the folder.
func (w way) into(id fsperm.FileID, name string) (string, bool) {
	at := slices.IndexFunc(w.places, func(p place) bool { return p.id == id })
	if at < 0 {
		return "", false
	}
	folder := w.places[at].path
	// The path of a root ends in a separator already.
	within := strings.TrimSuffix(folder, string(filepath.Separator)) + string(filepath.Separator)
	last := folder
	for _, next := range append(slices.Clone(w.places[at+1:]), place{path: w.to}) {
		if !strings.HasPrefix(next.path, within) {
			break
		}
		last = next.path
	}
	led := filepath.Join(name, strings.TrimPrefix(last, folder))
	if last != w.to {
		led += ", and from there to " + w.to
	}
	return led, true
}

// waysFrom returns the way from each of links. It fails where Loadline cannot
// follow a link that the system does follow, or cannot ask whether it does, as
// Windows takes the link's own path for another one. A link that the system cannot
// follow either is no way to anything that somebody could lose.
func waysFrom(fsys FS, links []string) ([]way, error) {
	ways := make([]way, 0, len(links))
	for _, link := range links {
		w, err := wayFrom(fsys, link)
		if err != nil {
			if _, broken := fsys.Follow(link); broken == nil || fsperm.TakenForAnother(link) != nil {
				return nil, fmt.Errorf("cannot tell where %s leads: %w", link, err)
			}
		}
		ways = append(ways, w)
	}
	return ways, nil
}

// onTheWay returns the first of ways that goes through the link id.
func onTheWay(ways []way, id fsperm.FileID) (way, bool) {
	at := slices.IndexFunc(ways, func(w way) bool { return w.passes(id) })
	if at < 0 {
		return way{}, false
	}
	return ways[at], true
}

// linksIn returns the links in folder, at any depth. It goes on past a folder
// that it cannot list, and returns the first error.
func linksIn(fsys FS, folder string) ([]string, error) {
	var found []string
	var failed error
	for folders := []string{folder}; len(folders) > 0; {
		at := folders[len(folders)-1]
		folders = folders[:len(folders)-1]
		inIt, links, err := fsys.List(at)
		if err != nil && failed == nil {
			failed = err
		}
		for _, name := range inIt {
			folders = append(folders, filepath.Join(at, name))
		}
		for _, name := range links {
			found = append(found, filepath.Join(at, name))
		}
	}
	slices.Sort(found)
	return found, failed
}
