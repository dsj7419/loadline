package protocol_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/protocol"
)

// commandTarget is the shape every command tool's target takes: a program
// name of the safe characters, at most 32 of them, and an optional ellipsis
// for whatever followed. Nothing of a command's arguments ever reaches it.
var commandTarget = regexp.MustCompile(`^[A-Za-z0-9_.+-]{1,32}( …)?$`)

func FuzzToolTarget(f *testing.F) {
	f.Add("Write", `D:\work\harbor-api\memory\notes.md`, "git push origin main", "https://example.com/a?token=x", "sk-example")
	f.Add("Bash", "notes.md", `API_KEY=secret curl https://example.com`, "ftp://host", "secret")
	f.Add("WebFetch", "", "", "https://user:pw@host:8443/p?q=1", "pw")
	f.Add("Grep", "", `& 'C:\x\y.exe' a`, "", "")
	// A seed whose quoted word at the start of a PowerShell command is a valid
	// program name: the one input that makes the canary property below fail on
	// a derivation that reads a quoted leading word as a program.
	f.Add("PowerShell", "", `'hunter2' | Set-Content key.txt`, "", "hunter2")

	f.Fuzz(func(t *testing.T, tool, file, command, address, canary string) {
		for _, out := range []string{
			protocol.ToolTarget(tool, protocol.ToolInput{FilePath: file, NotebookPath: file, Path: file, Command: command, URL: address}),
			protocol.ToolTarget("Bash", protocol.ToolInput{Command: command}),
			protocol.ToolTarget("PowerShell", protocol.ToolInput{Command: command}),
			protocol.ToolTarget("WebFetch", protocol.ToolInput{URL: address}),
		} {
			if out != "" && !protocol.ValidTarget(out) {
				t.Fatalf("ToolTarget output %q is not a valid target", out)
			}
		}

		for _, shell := range []string{"Bash", "PowerShell"} {
			out := protocol.ToolTarget(shell, protocol.ToolInput{Command: command})
			if out != "" && !commandTarget.MatchString(out) {
				t.Errorf("%s target %q holds more than a program name", shell, out)
			}
		}

		// A secret lives in an argument, in an assignment's quoted value and, in
		// PowerShell, in a quoted word at the start of a command. For each form the
		// target is known exactly and the canary can never belong to it, so a
		// derivation that let one through would not match. The program word
		// "curl" is fixed, so a quoted argument's target is always "curl …"
		// whatever the canary; a quoted word at the start of a PowerShell
		// command is a value, not a program, so its target is always empty, and so
		// is that of a command after an assignment whose value holds a quote.
		for _, c := range []struct {
			shell, command, want string
		}{
			{"Bash", `curl "` + canary + `"`, "curl …"},
			{"PowerShell", `curl "` + canary + `"`, "curl …"},
			{"PowerShell", `"` + canary + `" | Set-Content out`, ""},
			{"PowerShell", `'` + canary + `' | Set-Content out`, ""},
			{"Bash", `KEY="` + canary + `" curl ` + canary, ""},
			{"PowerShell", `KEY="` + canary + `" curl ` + canary, ""},
		} {
			if got := protocol.ToolTarget(c.shell, protocol.ToolInput{Command: c.command}); got != c.want {
				t.Errorf("%s target for %q = %q, want %q (a secret in a value must never surface)", c.shell, c.command, got, c.want)
			}
		}

		// The WebFetch target is the host alone. Whatever the URL, it never
		// carries the parts around a host: userinfo (before @), a path (/), a
		// query (?) or a fragment (#). This is asserted without recomputing the
		// host the way the rule does.
		if host := protocol.ToolTarget("WebFetch", protocol.ToolInput{URL: address}); strings.ContainsAny(host, "@/?# \t\r\n") {
			t.Errorf("WebFetch target %q from %q carries more than a host", host, address)
		}
	})
}
