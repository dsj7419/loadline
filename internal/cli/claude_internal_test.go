package cli

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
)

// The server can be started by an account-B hook, and so inherit B's
// CLAUDE_CONFIG_DIR. Claude Code's default dir still comes from the home
// directory alone, so that polling it unsets the variable.
func TestClaudeRunner_DefaultDirComesFromTheHomeDirAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude-b"))

	runner := claudeRunner(config.Config{ClaudePath: filepath.Join(home, "bin", "claude")}, home)

	if want := config.ResolveConfigDir("", home); runner.DefaultDir != want {
		t.Errorf("DefaultDir = %q, want %q", runner.DefaultDir, want)
	}
	if want := filepath.Join(home, "bin", "claude"); runner.Path != want {
		t.Errorf("Path = %q, want the configured %q", runner.Path, want)
	}
}
