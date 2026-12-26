package accountsetup

import (
	"path/filepath"
	"slices"

	"github.com/dsj7419/loadline/internal/fsperm"
)

// Connections is what Ties found.
type Connections struct {
	// Ties say what connects the account's folder with the main account's or
	// another account's, each as a sentence without its full stop.
	Ties []string
	// Elsewhere are the links of the main account and the others that lead to a
	// folder which is in none of theirs, said in the same way. Such a folder can
	// hold links into the account's, and Ties does not search it.
	Elsewhere []string
}

// Ties looks for what still needs the account's folder or leads out of it: the
// links in it that lead into the main account's, and those in the main account's
// and in others, the folders of other accounts, that lead into it or on through
// it, at any depth, and the files in it that have a name in the main one as well.
// Only when it finds nothing, and no error, may a text say that the account's
// folder can be deleted.
//
// It lists every folder in these and opens no file in them. An error says that
// it cannot tell.
func Ties(l Layout, others []string, fsys FS) (Connections, error) {
	out, _, err := linksInto(fsys, l.Folder, l.Main)
	if err != nil {
		return Connections{}, err
	}
	in, onward, err := linksInto(fsys, l.Main, l.Folder)
	if err != nil {
		return Connections{}, err
	}
	names, err := namesInBoth(fsys, l.Folder, l.Main)
	if err != nil {
		return Connections{}, err
	}
	ties, searched := slices.Concat(out, in, names), []string{l.Main}
	for _, other := range others {
		_, found, err := look(fsys, other)
		if err != nil {
			return Connections{}, err
		}
		if !found {
			continue
		}
		in, more, err := linksInto(fsys, other, l.Folder)
		if err != nil {
			return Connections{}, err
		}
		ties, onward, searched = append(ties, in...), append(onward, more...), append(searched, other)
	}
	return Connections{Ties: ties, Elsewhere: outside(fsys, onward, searched)}, nil
}

// Through returns the links in the folder from, or that folder itself, that lead
// into folder or on through it, each as a sentence without its full stop. Without
// one of the two folders there are none.
func Through(from, folder string, fsys FS) ([]string, error) {
	for _, path := range []string{from, folder} {
		if _, found, err := look(fsys, path); err != nil || !found {
			return nil, err
		}
	}
	ties, _, err := linksInto(fsys, from, folder)
	return ties, err
}

// linksInto returns the links in the folder from that lead into the folder to,
// or on through it, and the ways of the others that lead to a folder or to
// nothing.
func linksInto(fsys FS, from, to string) (into []string, onward []way, err error) {
	top, err := fsys.Follow(to)
	if err != nil {
		return nil, nil, err
	}
	links, err := linksIn(fsys, from)
	if err != nil {
		return nil, nil, err
	}
	for _, link := range append([]string{from}, links...) {
		w, err := wayFrom(fsys, link)
		if led, inside := w.into(top.ID, to); inside {
			into = append(into, link+" leads to "+led)
			if link == from {
				// So does everything in it.
				return into, nil, nil
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if led, err := fsys.Follow(link); err != nil || led.Folder {
			onward = append(onward, w)
		}
	}
	return into, onward, nil
}

// outside says of the ways that end in none of folders where they lead.
func outside(fsys FS, ways []way, folders []string) []string {
	var tops []fsperm.FileID
	for _, folder := range folders {
		if top, err := fsys.Follow(folder); err == nil {
			tops = append(tops, top.ID)
		}
	}
	var led []string
	for _, w := range ways {
		if !isIn(fsys, w.to, tops) {
			led = append(led, w.from+" leads to "+w.to)
		}
	}
	return led
}

// isIn reports whether path is one of the folders tops or in one. It goes by what
// the folders are and not by how path writes them. What does not exist of path is
// passed over.
func isIn(fsys FS, path string, tops []fsperm.FileID) bool {
	for {
		if entry, err := fsys.Follow(path); err == nil && slices.Contains(tops, entry.ID) {
			return true
		}
		above := filepath.Dir(path)
		if above == path {
			return false
		}
		path = above
	}
}

// namesInBoth returns the files directly in folder that are also directly in
// main, under whatever name.
func namesInBoth(fsys FS, folder, main string) ([]string, error) {
	inMain, err := filesOfSeveralNames(fsys, main)
	if err != nil {
		return nil, err
	}
	inFolder, err := filesOfSeveralNames(fsys, folder)
	if err != nil {
		return nil, err
	}
	var ties []string
	for path, id := range inFolder {
		for other, otherID := range inMain {
			if id == otherID {
				ties = append(ties, path+" is the same file as "+other)
			}
		}
	}
	slices.Sort(ties)
	return ties, nil
}

// filesOfSeveralNames returns the files directly in folder that have another
// name somewhere.
func filesOfSeveralNames(fsys FS, folder string) (map[string]fsperm.FileID, error) {
	names, err := fsys.Names(folder)
	if err != nil {
		return nil, err
	}
	files := map[string]fsperm.FileID{}
	for _, name := range names {
		path := filepath.Join(folder, name)
		entry, found, err := look(fsys, path)
		if err != nil {
			return nil, err
		}
		if found && !entry.Link && !entry.Folder && entry.Names > 1 {
			files[path] = entry.ID
		}
	}
	return files, nil
}
