package launch

import (
	"os/exec"
	"strings"
	"testing"
)

// sessionVars are some of the variables that sessionenv.Strip takes out.
var sessionVars = map[string]string{ //nolint:gosec // G101: canaries, not credentials
	"ANTHROPIC_API_KEY":               "sk-ant-canary",
	"ANTHROPIC_AUTH_TOKEN":            "auth-canary",
	"CLAUDE_CODE_OAUTH_TOKEN":         "oauth-canary",
	"CLAUDE_CONFIG_DIR":               `C:\Users\x\.claude-b`,
	"CLAUDE_CODE_USE_BEDROCK":         "1",
	"CLAUDECODE":                      "1",
	"OTEL_EXPORTER_OTLP_LOGS_HEADERS": "x-loadline-token=canary",
}

// userVars are some that it keeps.
var userVars = map[string]string{ //nolint:gosec // G101: canaries, not credentials
	"AWS_SECRET_ACCESS_KEY":          "aws-canary",
	"GOOGLE_APPLICATION_CREDENTIALS": `C:\Users\x\gcloud.json`,
	"AZURE_CLIENT_SECRET":            "azure-canary",
	"CLAUDE_CODE_GIT_BASH_PATH":      `D:\tools\git\bin\bash.exe`,
	"LOADLINE_HOME":                  `D:\loadline`,
	"MY_CLAUDE_NOTES":                "kept",
}

func assertSessionStripped(t *testing.T, what string, cmd *exec.Cmd) {
	t.Helper()
	seen := map[string]string{}
	for _, kv := range cmd.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		seen[strings.ToUpper(name)] = value
	}
	for name := range sessionVars {
		if _, ok := seen[name]; ok {
			t.Errorf("%s inherits %s from the session that started it", what, name)
		}
	}
	for name, value := range userVars {
		if seen[name] != value {
			t.Errorf("%s has %s=%q, want the user's %q", what, name, seen[name], value)
		}
	}
	if seen["PATH"] == "" {
		t.Errorf("%s has no PATH", what)
	}
}

func TestCommands_KeepTheSessionsClaudeVariablesOut(t *testing.T) {
	for name, value := range sessionVars {
		t.Setenv(name, value)
	}
	for name, value := range userVars {
		t.Setenv(name, value)
	}

	server, err := serverCommand("loadline", "serve")
	if err != nil {
		t.Fatal(err)
	}
	assertSessionStripped(t, "the server a hook starts", server)
	browser, err := windowedCommand("browser", "http://127.0.0.1:8289/login?code=0")
	if err != nil {
		t.Fatal(err)
	}
	assertSessionStripped(t, "the browser the server opens", browser)
}
