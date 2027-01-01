package accountcmd_test

import (
	"fmt"
	"testing"
)

// The reason is the path itself. Whether anything is there does not matter, and
// to find out can take long when it is on a server.
func TestAccountsAdd_WithAClaudePathThatCannotRun(t *testing.T) {
	for path, says := range map[string]string{
		`C:\R&D\npm\claude.cmd`: "'&' in its path; set claudePath in the Loadline config to claude's own claude.exe, or have claude in a folder without that character",
		`\\?\UNC\files\tools\claude.cmd`: `'?' in its path; begin that path with \\ and the server's name in place of the \\?\UNC\, ` +
			"in claudePath in the Loadline config or in the PATH entry that leads there",
	} {
		f := newAccountsFixture(t)
		f.configure(fmt.Sprintf(`{"claudePath": %q}`, path))

		got := f.run("", "add", "b", "--purpose", "x", "--yes")

		if got.code != 1 {
			t.Errorf("with %s, add = %d; want 1", path, got.code)
		}
		mustEqual(t, "stderr", got.stderr, "loadline: warning: the MCP servers dock, harbor are not copied: "+path+" is a batch file, and cmd.exe would act on the "+says+
			" (config.json is "+f.configFile()+"). Then run the command again; --no-mcp leaves them out.\n")
	}
}
