package accountsetup

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"

	"github.com/dsj7419/loadline/internal/fspath"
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
	// Out are the links in the account's folder that lead to a folder which is in
	// none of theirs, or to something outside its own that is not there, said in the
	// same way. Some programs that delete a folder also delete what the links in it
	// lead to.
	Out []string
}

// MissingError tells of an account that cannot be searched, as what its folder is
// on or leads to is not there now.
type MissingError struct {
	Folder  string
	Missing string
}

func (e *MissingError) Error() string {
	return fmt.Sprintf("%s cannot be searched, as %s is not there now", e.Folder, e.Missing)
}

// Ties looks for what still needs the account's folder or leads out of it: the
// links in it that lead to another folder, and those in the main account's folder
// and in others, the folders of other accounts, that lead into it or on through
// it, at any depth, and the files in it that have a name in the main one as well.
// Only when it finds nothing, and no error, may a text say that the account's
// folder can be deleted.
//
// It lists every folder in these and opens no file in them. It goes on past what
// it cannot search: the error joins the reasons, first a MissingError for each account
// that is missing but can be back, and the connections are those it found.
func Ties(l Layout, others []string, fsys FS) (Connections, error) {
	var missing, unsearched []error
	theirs := []string{l.Main}
	// beside are those that are not a link to the account's folder.
	beside := []string{l.Main}
	for _, other := range others {
		found, err := lookForAccount(fsys, other)
		if gone := (*MissingError)(nil); errors.As(err, &gone) {
			missing = append(missing, err)
			continue
		}
		if err != nil {
			unsearched = append(unsearched, err)
			continue
		}
		if !found {
			continue
		}
		theirs = append(theirs, other)
		if !leadToOne(fsys, other, l.Folder) {
			beside = append(beside, other)
		}
	}
	ties, leaving, errs := linksInto(fsys, l.Folder, beside...)
	unsearched = append(unsearched, errs...)
	in, onward, errs := linksInto(fsys, l.Main, l.Folder)
	unsearched = append(unsearched, errs...)
	names, errs := namesInBoth(fsys, l.Folder, l.Main)
	unsearched = append(unsearched, errs...)
	ties = slices.Concat(ties, in, names)
	for _, other := range theirs[1:] {
		in, more, errs := linksInto(fsys, other, l.Folder)
		ties, onward = append(ties, in...), append(onward, more...)
		unsearched = append(unsearched, errs...)
	}
	return Connections{
		Ties:      ties,
		Elsewhere: outside(fsys, onward, theirs...),
		Out:       outside(fsys, leaving, l.Folder),
	}, joined(slices.Concat(missing, unsearched))
}

// joined returns errs as one error, with each text once: one cause can end the
// search in several places.
func joined(errs []error) error {
	said := map[string]bool{}
	var once []error
	for _, err := range errs {
		if text := err.Error(); !said[text] {
			said[text] = true
			once = append(once, err)
		}
	}
	return errors.Join(once...)
}

// Through returns the links in the folder from, or that folder itself, that lead
// into folder or on through it, each as a sentence without its full stop. There are
// none without folder, nor without from, unless that can be back: then the error is
// a MissingError. As with Ties, an error does not take back what was found.
func Through(from, folder string, fsys FS) ([]string, error) {
	if _, found, err := look(fsys, folder); err != nil || !found {
		return nil, err
	}
	if found, err := lookForAccount(fsys, from); err != nil || !found {
		return nil, err
	}
	ties, _, errs := linksInto(fsys, from, folder)
	return ties, joined(errs)
}

// lookForAccount reports whether folder, that of another account, is there. It
// fails where the drive that it is on is not, or what it leads to as a link: that
// can be back, with links that need the account's folder.
func lookForAccount(fsys FS, folder string) (bool, error) {
	_, found, err := look(fsys, folder)
	if err != nil {
		return false, err
	}
	if found {
		if _, err := fsys.Follow(folder); !errors.Is(err, fs.ErrNotExist) {
			return err == nil, err
		}
	}
	w, err := wayFrom(fsys, folder)
	if err != nil {
		return false, err
	}
	drive, _ := rootAndNames(w.to)
	_, present, err := look(fsys, drive)
	switch {
	case err != nil:
		return false, err
	case !present:
		return false, &MissingError{Folder: folder, Missing: drive}
	case found:
		return false, &MissingError{Folder: folder, Missing: w.to}
	}
	return false, nil
}

// linksInto returns the links in the folder from that lead into one of the folders
// to, or on through it, and the ways of the others that lead to a folder or to
// nothing. Of two paths to one folder it names the first. It goes on past what it
// cannot search, and returns why it cannot.
func linksInto(fsys FS, from string, to ...string) (into []string, onward []way, errs []error) {
	tops := map[fspath.FileID]string{}
	for _, folder := range to {
		top, err := fsys.Follow(folder)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if tops[top.ID] == "" {
			tops[top.ID] = folder
		}
	}
	links, unlisted := linksIn(fsys, from)
	errs = append(errs, unlisted...)
	for _, link := range append([]string{from}, links...) {
		w, err := wayFrom(fsys, link)
		if led, inside := w.into(tops); inside {
			into = append(into, link+" leads to "+led)
			if link == from {
				// So does everything in it.
				return into, nil, errs
			}
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if led, err := fsys.Follow(link); err != nil || led.Folder {
			onward = append(onward, w)
		}
	}
	return into, onward, errs
}

// outside says of the ways that end in none of folders where they lead.
func outside(fsys FS, ways []way, folders ...string) []string {
	var tops []fspath.FileID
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
func isIn(fsys FS, path string, tops []fspath.FileID) bool {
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
// main, under whatever name, and why it cannot look at others.
func namesInBoth(fsys FS, folder, main string) (ties []string, errs []error) {
	inMain, errs := filesOfSeveralNames(fsys, main)
	inFolder, more := filesOfSeveralNames(fsys, folder)
	for path, id := range inFolder {
		for other, otherID := range inMain {
			if id == otherID {
				ties = append(ties, path+" is the same file as "+other)
			}
		}
	}
	slices.Sort(ties)
	return ties, append(errs, more...)
}

// filesOfSeveralNames returns the files directly in folder that have another
// name somewhere, and why it cannot look at others.
func filesOfSeveralNames(fsys FS, folder string) (files map[string]fspath.FileID, errs []error) {
	names, err := fsys.Names(folder)
	if err != nil {
		return nil, []error{err}
	}
	files = map[string]fspath.FileID{}
	for _, name := range names {
		path := filepath.Join(folder, name)
		entry, found, err := look(fsys, path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if found && !entry.Link && !entry.Folder && entry.Names > 1 {
			files[path] = entry.ID
		}
	}
	return files, errs
}
