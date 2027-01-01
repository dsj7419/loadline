package daemon

import (
	"context"
	"fmt"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/store"
)

// MayStart returns why a server of the running program, which is version, must
// not start yet, or nil when it may. Sessions go on starting the installed
// program, which keeps no history at all when it cannot read the one it finds.
// So while another version is installed, a server starts only where it leaves
// the history's format as it is.
//
// The installed version can be the newer one, which nothing here tells, so the
// advice to install names the version that takes its place.
func MayStart(ctx context.Context, paths config.Paths, version string) error {
	// Nearly every server is the installed program, started by a hook, so that
	// is asked first, and the comparison, which reads both programs, last.
	if selfinstall.RunsInstalled(paths.DataDir) || store.SchemaStays(ctx, paths.DBFile) {
		return nil
	}
	another, err := selfinstall.AnotherInstalled(paths.DataDir)
	if err != nil {
		return fmt.Errorf("the installed Loadline cannot be compared with this one, "+
			"and may not be able to read the history that this one writes: %w%s", err, selfinstall.CompareAdvice)
	}
	if another {
		return fmt.Errorf("another version of Loadline is installed, which may not be able to read the history that this one writes; "+
			"run loadline install first, which replaces it with this one, %s", version)
	}
	return nil
}
