package cli

import (
	"runtime/debug"
	"strings"
)

// Version is the version that this Loadline calls itself. The build of a release
// and make build stamp it with
// -ldflags "-X github.com/dsj7419/loadline/internal/cli.Version=<version>".
// It stays "dev" when neither the build nor Go says which version it is, as with
// go build in a working copy.
var Version = "dev"

// go install of a published version stamps nothing, but Go records which one
// it is. It can give a working copy a version as well, by the last tag in git,
// but a checksum only to a module that it has downloaded.
func init() {
	if info, ok := debug.ReadBuildInfo(); ok && Version == "dev" && info.Main.Sum != "" {
		Version = strings.TrimPrefix(info.Main.Version, "v")
	}
}
