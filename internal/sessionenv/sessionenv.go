// Package sessionenv takes out of an environment what belongs to the Claude
// Code session whose hook started Loadline: its account's API key or token, the
// ingest token, and what ties a process to the session. No program that
// Loadline starts has a use for any of it, and a claude that runs for another
// account would sign in with that key or token.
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
// StartLimit at once: a start that it led to would choose the account anew. No
// process that such a claude leaves behind may start a session later, since the
// user's own loadline start would refuse there. In Claude Code 2.1.358, claude
// agents --json --all, which the server runs again and again, leaves none.
const (
	StartsVar  = "LOADLINE_STARTS"
	StartLimit = 10
)

// sessionPrefixes start the names of the variables Strip removes. Claude Code
// marks its child processes with CLAUDECODE. Cloud providers' own variables,
// such as AWS_*, stay: a Bedrock or Vertex account's own claude may need them,
// and without CLAUDE_CODE_USE_* no other account uses them.
var sessionPrefixes = []string{"ANTHROPIC_", "CLAUDE_", "CLAUDECODE", "OTEL_"}

// gitBashPathVar is the one Claude Code variable Strip keeps. It holds no
// credential, and on Windows it can be all that leads Claude Code to a Git Bash
// that is not on PATH.
const gitBashPathVar = "CLAUDE_CODE_GIT_BASH_PATH"

// Strip returns environ, in the form os.Environ gives, without StartsVar and
// without the variables of a Claude Code session: those whose names start with
// ANTHROPIC_, CLAUDE_, CLAUDECODE or OTEL_, except CLAUDE_CODE_GIT_BASH_PATH.
// On Windows, where the names of variables ignore case, they match in any case.
// The result is a new slice.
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
