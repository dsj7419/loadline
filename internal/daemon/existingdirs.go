package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fspath"
)

// errNoDir is checkDir's answer for a dir that is gone, or never was.
var errNoDir = errors.New("no such folder")

// maxLinks is how many links answers follows, as many as Linux does.
const maxLinks = 40

// linkTarget is fslink.Target. Tests replace it to change what is there while
// checkDir looks.
var linkTarget = fslink.Target

// checkDir returns nil when dir is a directory on disk, so that claude may
// run for it, and otherwise why not. claude creates the directory it is
// pointed at, and Loadline only observes: a mistyped account in the config, or
// a dir the user has since deleted, must stay as it is.
//
// The error is errNoDir only when the file system answered and dir is not
// there. "Not found" alone does not say so: Windows gives it for a folder on a
// drive that is away too. On Linux and macOS the folder that a drive is mounted
// in is empty while the drive is away, so what was below it counts as gone.
func checkDir(dir domain.ConfigDir) error {
	err := lookForDir(dir)
	if !fspath.SaysNotThere(err) {
		return err
	}
	if err := answers(string(dir)); err != nil {
		return err
	}
	// The drive, or dir, can have come back since the first look.
	err = lookForDir(dir)
	if !fspath.SaysNotThere(err) {
		return err
	}
	return errNoDir
}

func lookForDir(dir domain.ConfigDir) error {
	info, err := os.Stat(string(dir))
	if err == nil && !info.IsDir() {
		return fmt.Errorf("%w: it is a file", errNoDir)
	}
	return err
}

// answers returns nil when the file system that name, which is not there, would
// be on answers, and otherwise why that cannot be told. It goes up from name to
// the nearest one that is there. If that is a link, the question goes on at its
// target, as nothing below the link is there. Anything else is an answer, but
// none on name itself: on Windows, fslink.Target can give another folder for a
// link that leads nowhere. config.CheckAbsent goes up too, but takes a file
// behind a broken link for one that may be there.
func answers(name string) error {
	for links := 0; links <= maxLinks; {
		target, err := linkTarget(name)
		switch {
		case errors.Is(err, fslink.ErrNotALink):
			return nil
		case err == nil:
			name = target
			links++
			continue
		case !fspath.SaysNotThere(err):
			return err
		}
		// filepath.Dir would take out a ".." that stands behind a link, which
		// the system follows first.
		folder, _ := filepath.Split(name)
		above := strings.TrimSuffix(folder, string(filepath.Separator))
		if above == filepath.VolumeName(name) {
			above = folder
		}
		if above == name {
			return fmt.Errorf("%s does not answer: %w", name, err)
		}
		name = above
	}
	return fmt.Errorf("it leads through more than %d links", maxLinks)
}

// droppedDirs holds the dirs left out of polling because checkDir did not find
// them, until an event names them again.
type droppedDirs struct {
	mu   sync.Mutex
	dirs map[domain.ConfigDir]bool
}

func newDroppedDirs() *droppedDirs {
	return &droppedDirs{dirs: make(map[domain.ConfigDir]bool)}
}

// drop leaves dir out of the dirs to poll until an event names it.
func (d *droppedDirs) drop(dir domain.ConfigDir) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.dirs[dir] = true
}

// named notes that an event named dir, which brings it back if dropped.
func (d *droppedDirs) named(dir domain.ConfigDir) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.dirs, dir)
}

// known returns dirs without the dropped ones, in a slice of its own.
func (d *droppedDirs) known(dirs []domain.ConfigDir) []domain.ConfigDir {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(dirs), func(dir domain.ConfigDir) bool { return d.dirs[dir] })
}
