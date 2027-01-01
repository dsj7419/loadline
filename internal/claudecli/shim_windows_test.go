package claudecli

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
)

// writeShim writes a stand-in for the claude.cmd that an npm install leaves
// on PATH. It prints the arguments it received and CLAUDE_CONFIG_DIR.
func writeShim(t *testing.T, dir string) string {
	t.Helper()

	path := filepath.Join(dir, "claude.cmd")
	filetest.Batch(t, path, "echo args=%* dir=%CLAUDE_CONFIG_DIR%")
	return path
}
