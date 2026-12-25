package cli

import (
	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/config"
)

// claudeRunner runs the claude binary the config names. Claude Code's
// default config dir comes from the home directory alone: the server may
// have been started by another account's hook, and inherited that
// account's CLAUDE_CONFIG_DIR, which polling the default dir must clear.
func claudeRunner(cfg config.Config, home string) claudecli.Exec {
	return claudecli.Exec{Path: cfg.ClaudePath, DefaultDir: config.ResolveConfigDir("", home)}
}

// mcpClaude is claudeRunner for adding MCP servers, which claude has more time
// for.
func mcpClaude(cfg config.Config, home string) claudecli.Exec {
	claude := claudeRunner(cfg, home)
	claude.Timeout = claudecli.MCPAddTimeout
	return claude
}
