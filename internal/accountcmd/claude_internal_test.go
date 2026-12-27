package accountcmd

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
)

// An error says that claude was stopped after claudecli.MCPAddTimeout, so it has
// to have that long, and not the ten seconds of the other calls.
func TestMCPClaude_HasTheTimeThatAddingAServerTakes(t *testing.T) {
	home := t.TempDir()
	cfg := config.Config{ClaudePath: filepath.Join(home, "bin", "claude")}

	want := claudecli.NewExec(cfg, home)
	want.Timeout = claudecli.MCPAddTimeout
	if got := mcpClaude(cfg, home); got != want {
		t.Errorf("mcpClaude = %+v; want %+v", got, want)
	}
}
