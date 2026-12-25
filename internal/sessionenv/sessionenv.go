// Package sessionenv takes out of an environment what belongs to the Claude
// Code session whose hook started Loadline. A hook runs with its session's
// environment, which carries that session's settings file's env: its
// account's API key or token, the ingest token in the OpenTelemetry headers,
// and the variables that tie a process to the session. The processes
// Loadline starts for itself, the server and the browser and claude for
// every account, have no use for any of it, and claude would take another
// account's credentials for its own.
package sessionenv

import (
	"runtime"
	"strings"
)

// StartsVar is the variable in which loadline start tells the claude it runs
// how many starts led to it. A claude on PATH can itself run loadline start,
// which then finds that claude again. So a start that StartLimit others led to
// runs nothing.
//
// A claude that Loadline runs for itself, for an account it chose, gets
// StartLimit at once: a start that it led to would choose the account anew. That
// assumes that no process it leaves behind starts a session later, in which the
// user's own loadline start would then refuse. In Claude Code 2.1.358, claude
// agents --json --all, which the server runs again and again, leaves none.
const (
	StartsVar  = "LOADLINE_STARTS"
	StartLimit = 10
)

// sessionPrefixes start the names of the variables Strip removes. Claude
// Code reads its configuration and credentials from ANTHROPIC_* and
// CLAUDE_*, marks its child processes with CLAUDECODE, and exports
// telemetry as OTEL_* says. Cloud providers' own variables, such as AWS_*,
// stay: a Bedrock or Vertex account's own claude may need them, and without
// CLAUDE_CODE_USE_* no other account uses them.
var sessionPrefixes = []string{"ANTHROPIC_", "CLAUDE_", "CLAUDECODE", "OTEL_"}

// gitBashPathVar is the one Claude Code variable Strip keeps. It holds no
// credential, and Claude Code on Windows finds a Git Bash installed
// somewhere unusual only through it: without it, every claude Loadline runs
// would fail there.
const gitBashPathVar = "CLAUDE_CODE_GIT_BASH_PATH"

// Strip returns environ, in the form os.Environ gives, without StartsVar and
// without the entries whose names start with ANTHROPIC_, CLAUDE_, CLAUDECODE
// or OTEL_, except CLAUDE_CODE_GIT_BASH_PATH. Windows treats variable names as
// case-insensitive, so there the names match in any case. It does not modify
// environ.
func Strip(environ []string) []string {
	return strip(environ, runtime.GOOS == "windows")
}

func strip(environ []string, foldCase bool) []string {
	kept := make([]string, 0, len(environ))
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if !isSessionVar(name, foldCase) {
			kept = append(kept, entry)
		}
	}
	return kept
}

func isSessionVar(name string, foldCase bool) bool {
	if foldCase {
		name = strings.ToUpper(name)
	}
	switch name {
	case gitBashPathVar:
		return false
	case StartsVar:
		return true
	}
	for _, prefix := range sessionPrefixes {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}
