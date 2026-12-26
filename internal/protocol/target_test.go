package protocol_test

import (
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/protocol"
)

// u202e is a right-to-left override, a format character (Unicode Cf) that must
// never reach a target, held as its own bytes so the source shows no reorder.
const u202e = "\u202e"

func TestToolTarget(t *testing.T) {
	longSegment := strings.Repeat("a", 60)
	longProgram := strings.Repeat("a", 33)
	for name, tc := range map[string]struct {
		tool string
		in   protocol.ToolInput
		want string
		// forbid is a substring the output must never hold, such as a secret
		// from a command's arguments or assignments.
		forbid string
	}{
		"a Windows file path": {
			tool: "Write", in: protocol.ToolInput{FilePath: `D:\work\harbor-api\memory\notes.md`}, want: `…\memory\notes.md`,
		},
		"a Unix file path": {
			tool: "Edit", in: protocol.ToolInput{FilePath: "/srv/acme/harbor-api/src/main.go"}, want: "…/src/main.go",
		},
		"a bare file name": {
			tool: "Read", in: protocol.ToolInput{FilePath: "notes.md"}, want: "notes.md",
		},
		"a notebook path": {
			tool: "NotebookEdit", in: protocol.ToolInput{NotebookPath: "/work/analysis/run.ipynb"}, want: "…/analysis/run.ipynb",
		},
		"a glob path": {
			tool: "Glob", in: protocol.ToolInput{Path: "/work/harbor-api/src"}, want: "…/harbor-api/src",
		},
		"a grep path": {
			tool: "Grep", in: protocol.ToolInput{Path: `C:\work\logs`}, want: `…\work\logs`,
		},
		"a root with a single segment": {
			tool: "Read", in: protocol.ToolInput{FilePath: "/notes.md"}, want: "…/notes.md",
		},
		"a path that ends with a separator": {
			tool: "Grep", in: protocol.ToolInput{Path: `C:\work\logs\`}, want: `…\work\logs`,
		},
		"a segment longer than 48 runes": {
			tool: "Write", in: protocol.ToolInput{FilePath: longSegment}, want: strings.Repeat("a", 47) + "…",
		},
		"a path with a format character": {
			tool: "Write", in: protocol.ToolInput{FilePath: "sec" + u202e + "ret.md"}, want: "",
		},
		"a command": {
			tool: "Bash", in: protocol.ToolInput{Command: "git push origin main"}, want: "git …",
		},
		"a command with a leading assignment": {
			tool: "Bash", in: protocol.ToolInput{Command: "API_KEY=sk-example-123 curl https://example.com/x"},
			want: "curl …", forbid: "sk-example",
		},
		"a command with a secret argument": {
			tool: "Bash", in: protocol.ToolInput{Command: "mysql -psecret-example"}, want: "mysql …", forbid: "secret-example",
		},
		"a quoted program with spaces": {
			tool: "Bash", in: protocol.ToolInput{Command: `"C:\Program Files\Tool\tool.exe" --x`}, want: "tool.exe …",
		},
		"a PowerShell call operator": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `& 'C:\x\y.exe' a`}, want: "y.exe …",
		},
		"a PowerShell dot source": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `. .\build.ps1 -Verbose`}, want: "build.ps1 …",
		},
		"a PowerShell cmdlet": {
			tool: "PowerShell", in: protocol.ToolInput{Command: "Get-Content secret.txt"}, want: "Get-Content …", forbid: "secret",
		},
		"a PowerShell quoted leading value": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `"hunter2" | ConvertTo-SecureString -AsPlainText -Force`}, want: "", forbid: "hunter2",
		},
		"a PowerShell single-quoted leading value": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `'hunter2' | Set-Content key.txt`}, want: "", forbid: "hunter2",
		},
		"a PowerShell numeric leading value": {
			tool: "PowerShell", in: protocol.ToolInput{Command: "123456 | Out-File pin.txt"}, want: "", forbid: "123456",
		},
		"a Bash number before a separator": {
			tool: "Bash", in: protocol.ToolInput{Command: "5/hunter2"}, want: "", forbid: "hunter2",
		},
		"a Bash fraction before a separator": {
			tool: "Bash", in: protocol.ToolInput{Command: ".5/hunter2"}, want: "", forbid: "hunter2",
		},
		"a Bash operator before a separator": {
			tool: "Bash", in: protocol.ToolInput{Command: "-split/hunter2 x"}, want: "", forbid: "hunter2",
		},
		"a PowerShell call with its word on the next line": {
			tool: "PowerShell", in: protocol.ToolInput{Command: "&\n\"./a b/hunter2\""}, want: "", forbid: "hunter2",
		},
		"a PowerShell number before a separator": {
			tool: "PowerShell", in: protocol.ToolInput{Command: "5/hunter2"}, want: "", forbid: "hunter2",
		},
		"a PowerShell fraction before a separator": {
			tool: "PowerShell", in: protocol.ToolInput{Command: ".5/hunter2"}, want: "", forbid: "hunter2",
		},
		"a PowerShell leading operator": {
			tool: "PowerShell", in: protocol.ToolInput{Command: "-join $parts"}, want: "",
		},
		"a Bash quoted word that is no path": {
			tool: "Bash", in: protocol.ToolInput{Command: `"hunter2" | ConvertTo-SecureString -AsPlainText -Force`}, want: "", forbid: "hunter2",
		},
		"a Bash quoted word with a separator inside": {
			tool: "Bash", in: protocol.ToolInput{Command: `'vault/hunter2' > key.txt`}, want: "", forbid: "hunter2",
		},
		"a Bash number": {
			tool: "Bash", in: protocol.ToolInput{Command: "482913 | clip"}, want: "", forbid: "482913",
		},
		"a Bash quoted path from the current folder": {
			tool: "Bash", in: protocol.ToolInput{Command: `"./my tools/run.sh" x`}, want: "run.sh …",
		},
		"a PowerShell operator before a separator": {
			tool: "PowerShell", in: protocol.ToolInput{Command: "-split/hunter2 x"}, want: "", forbid: "hunter2",
		},
		"an unterminated quote": {
			tool: "Bash", in: protocol.ToolInput{Command: "'unterminated"}, want: "",
		},
		"a program name over 32 runes": {
			tool: "Bash", in: protocol.ToolInput{Command: longProgram + " arg"}, want: "",
		},
		"a quoted assignment value": {
			tool: "Bash", in: protocol.ToolInput{Command: `AUTH="Bearer sk-example-123" curl https://example.com`},
			want: "", forbid: "sk-example",
		},
		"a quoted assignment value with a space": {
			tool: "Bash", in: protocol.ToolInput{Command: `PGPASSWORD='my pass' psql -h db`}, want: "", forbid: "my pass",
		},
		"a named author assignment": {
			tool: "Bash", in: protocol.ToolInput{Command: `GIT_AUTHOR_NAME="Jane Roe" git commit`}, want: "", forbid: "Jane Roe",
		},
		"a subshell": {
			tool: "Bash", in: protocol.ToolInput{Command: "(API_KEY=sk-example-123 curl https://example.com)"},
			want: "", forbid: "sk-example",
		},
		"a PowerShell environment assignment": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `$env:API_KEY='sk-example-123'; curl https://example.com`},
			want: "", forbid: "sk-example",
		},
		"a web address with a user, port, path and query": {
			tool: "WebFetch", in: protocol.ToolInput{URL: "https://user:pw@example.com:8443/a?token=x"}, //nolint:gosec // G101: a deliberate password in a URL; the test proves only the host is kept
			want: "example.com", forbid: "token",
		},
		"a web address with an IPv6 host": {
			tool: "WebFetch", in: protocol.ToolInput{URL: "http://[fe80::1%25hunter2]:8080/"}, want: "", forbid: "hunter2",
		},
		"a web address in another script": {
			tool: "WebFetch", in: protocol.ToolInput{URL: "https://ex\u0430mple.com/"}, want: "",
		},
		"a web address that is not http": {
			tool: "WebFetch", in: protocol.ToolInput{URL: "ftp://example.com"}, want: "",
		},
		"a glob with no path": {
			tool: "Glob", in: protocol.ToolInput{}, want: "",
		},
		"a question": {
			tool: "AskUserQuestion", in: protocol.ToolInput{FilePath: "notes.md"}, want: "",
		},
		"a web search": {
			tool: "WebSearch", in: protocol.ToolInput{}, want: "",
		},
		"an MCP tool": {
			tool: "mcp__example__query", in: protocol.ToolInput{FilePath: "notes.md", Command: "ls"}, want: "",
		},
		"an unknown tool with a file path": {
			tool: "Delete", in: protocol.ToolInput{FilePath: "notes.md"}, want: "",
		},

		// A first word that is not a clean path keeps nothing: the tail after
		// its last separator is never taken before the whole word is judged.
		"a PowerShell quoted path fragment": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `$t="vault/Passw0rd123 note"`}, want: "", forbid: "Passw0rd123",
		},
		"a PowerShell parenthesised string": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `("vault/Passw0rd123 note") | Set-Content f`}, want: "", forbid: "Passw0rd123",
		},
		"a PowerShell quoted Windows path with a name": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `$p="C:\Users\Jane Roe\x.txt"`}, want: "", forbid: "Jane",
		},
		"a PowerShell method call": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `[IO.File]::ReadAllText("C:\Program Files\x.txt")`}, want: "", forbid: "Program",
		},
		"a PowerShell call without a space": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `&"C:\Program Files\x\tool.exe" a`}, want: "", forbid: "Program",
		},
		"a Bash append assignment": {
			tool: "Bash", in: protocol.ToolInput{Command: `X+="vault/Passw0rd123 note" cmd`}, want: "", forbid: "Passw0rd123",
		},
		"a Bash redirection first": {
			tool: "Bash", in: protocol.ToolInput{Command: `>/tmp/out.txt cmd`}, want: "", forbid: "out.txt",
		},

		// Clean first words still give a target.
		"a relative script": {
			tool: "Bash", in: protocol.ToolInput{Command: "./run.sh"}, want: "run.sh",
		},
		"a home path": {
			tool: "Bash", in: protocol.ToolInput{Command: "~/bin/x"}, want: "x",
		},
		"a backslash-escaped name": {
			tool: "Bash", in: protocol.ToolInput{Command: `\ls -a`}, want: "ls …",
		},
		"a Windows program with an argument": {
			tool: "Bash", in: protocol.ToolInput{Command: `C:\x\y.exe a`}, want: "y.exe …",
		},
		"a quoted Program Files path": {
			tool: "Bash", in: protocol.ToolInput{Command: `"C:\Program Files (x86)\T\t.exe" a`}, want: "t.exe …",
		},
		"a PowerShell call to a Program Files path": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `& "C:\Program Files (x86)\T\t.exe" a`}, want: "t.exe …",
		},
		"a PowerShell call to an unquoted path": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `& C:\x\y.exe a`}, want: "y.exe …",
		},
		"an empty assignment then a program": {
			tool: "Bash", in: protocol.ToolInput{Command: "IFS= read -r x"}, want: "read …",
		},
		"a Bash dot source": {
			tool: "Bash", in: protocol.ToolInput{Command: ". ./env.sh"}, want: "env.sh",
		},
		"a digit-leading program": {
			tool: "Bash", in: protocol.ToolInput{Command: "7z.exe backup"}, want: "",
		},
		"a digit-leading program after a call": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `& C:\tools\7z.exe a`}, want: "",
		},
		"a digit-leading program without a call": {
			tool: "PowerShell", in: protocol.ToolInput{Command: `C:\tools\7z.exe a`}, want: "", forbid: "7z",
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := protocol.ToolTarget(tc.tool, tc.in)

			if got != tc.want {
				t.Errorf("ToolTarget(%q, %+v) = %q, want %q", tc.tool, tc.in, got, tc.want)
			}
			if tc.forbid != "" && strings.Contains(got, tc.forbid) {
				t.Errorf("ToolTarget(%q, %+v) = %q, which holds the secret %q", tc.tool, tc.in, got, tc.forbid)
			}
			if got != "" && !protocol.ValidTarget(got) {
				t.Errorf("ToolTarget(%q, %+v) = %q, which is not a valid target", tc.tool, tc.in, got)
			}
		})
	}
}

// A first word holding a character outside the allowed set gives no target in
// either shell, even with a separator behind it that an unchecked strip would
// have leaked as a tail.
func TestToolTarget_ForbiddenFirstWordCharacters(t *testing.T) {
	commands := []string{
		"$x/secret", "=x/secret", "(x/secret", "[x/secret", "{x/secret",
		"<x/secret", ">x/secret", "|x/secret", ";x/secret", "&x/secret",
		"#x/secret", "!x/secret", ",x/secret", "@x/secret", "%x/secret",
		"*x/secret", "`x/secret", "a:b/secret", "café/secret",
	}
	for _, command := range commands {
		for _, shell := range []string{"Bash", "PowerShell"} {
			if got := protocol.ToolTarget(shell, protocol.ToolInput{Command: command}); got != "" {
				t.Errorf("%s ToolTarget(%q) = %q, want \"\" (the tail must never surface)", shell, command, got)
			}
		}
	}
}

func TestValidTarget(t *testing.T) {
	for name, tc := range map[string]struct {
		s    string
		want bool
	}{
		"a short path":        {"…/src/main.go", true},
		"empty":               {"", true},
		"128 runes":           {strings.Repeat("a", 128), true},
		"129 runes":           {strings.Repeat("a", 129), false},
		"a control character": {"a\x1bb", false},
		"a format character":  {"a" + u202e + "b", false},
		"invalid UTF-8":       {"a\xffb", false},
		"128 multibyte runes": {strings.Repeat("é", 128), true},
		"129 multibyte runes": {strings.Repeat("é", 129), false},
		"an ellipsis is fine": {"…", true},
	} {
		t.Run(name, func(t *testing.T) {
			if got := protocol.ValidTarget(tc.s); got != tc.want {
				t.Errorf("ValidTarget(%q) = %v, want %v", tc.s, got, tc.want)
			}
		})
	}
}
