package accountsetup

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/dsj7419/loadline/internal/fspath"
)

// ErrLeadsElsewhere is the answer of Apply and CopyMCPServers where the steps were
// planned for other folders than their paths lead to by now. To plan and apply
// again asks about those.
var ErrLeadsElsewhere = errors.New("leads elsewhere than when Loadline looked")

// places are the paths that an account's steps go by, each with where it led when
// the steps were planned (FS.Place).
type places map[string]string

func placesOf(l Layout, fsys FS) places {
	found := places{}
	for _, path := range []string{l.Main, l.Folder, filepath.Join(l.Folder, settingsFile), l.Bin} {
		if path != "" {
			found[path] = fsys.Place(path)
		}
	}
	return found
}

// check returns ErrLeadsElsewhere for the first path that leads elsewhere by now.
func (p places) check() error {
	for _, path := range slices.Sorted(maps.Keys(p)) {
		if fspath.Place(path) != p[path] {
			return fmt.Errorf("%s %w", path, ErrLeadsElsewhere)
		}
	}
	return nil
}
