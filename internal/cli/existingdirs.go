package cli

import (
	"errors"
	"os"
	"slices"
	"sync"

	"github.com/dsj7419/loadline/internal/domain"
)

// checkDir returns nil when dir is a directory on disk, so that claude may
// run for it, and otherwise why not. claude creates the directory it is
// pointed at, and Loadline only observes: a mistyped account in the config, or
// a dir the user has since deleted, must stay as it is.
func checkDir(dir domain.ConfigDir) error {
	info, err := os.Stat(string(dir))
	if err == nil && !info.IsDir() {
		return errors.New("not a directory")
	}
	return err
}

// droppedDirs holds the dirs left out of polling for being missing, until an
// event names them again.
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
