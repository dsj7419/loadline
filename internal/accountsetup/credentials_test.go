package accountsetup_test

import (
	"slices"
	"testing"

	"github.com/dsj7419/loadline/internal/accountsetup"
)

func TestSharedCredentials(t *testing.T) {
	for _, tt := range []struct {
		name, settings string
		want           []string
	}{
		{"an API key", `{"env": {"ANTHROPIC_API_KEY": "example"}}`, []string{"ANTHROPIC_API_KEY"}},
		{"a token", `{"env": {"ANTHROPIC_AUTH_TOKEN": "example"}}`, []string{"ANTHROPIC_AUTH_TOKEN"}},
		{"an OAuth token", `{"env": {"CLAUDE_CODE_OAUTH_TOKEN": "example"}}`, []string{"CLAUDE_CODE_OAUTH_TOKEN"}},
		{"Bedrock", `{"env": {"CLAUDE_CODE_USE_BEDROCK": "1"}}`, []string{"CLAUDE_CODE_USE_BEDROCK"}},
		{"Vertex", `{"env": {"CLAUDE_CODE_USE_VERTEX": "1"}}`, []string{"CLAUDE_CODE_USE_VERTEX"}},
		{"Foundry", `{"env": {"CLAUDE_CODE_USE_FOUNDRY": "1"}}`, []string{"CLAUDE_CODE_USE_FOUNDRY"}},
		{"Mantle", `{"env": {"CLAUDE_CODE_USE_MANTLE": "1"}}`, []string{"CLAUDE_CODE_USE_MANTLE"}},
		{"Claude Platform on AWS", `{"env": {"CLAUDE_CODE_USE_ANTHROPIC_AWS": "1"}}`, []string{"CLAUDE_CODE_USE_ANTHROPIC_AWS"}},
		{
			"Claude Models on Google Cloud", `{"env": {"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD": "1"}}`,
			[]string{"CLAUDE_CODE_USE_ANTHROPIC_GOOGLE_CLOUD"},
		},
		{"a profile", `{"env": {"ANTHROPIC_PROFILE": "example"}}`, []string{"ANTHROPIC_PROFILE"}},
		{
			"federation", `{"env": {"ANTHROPIC_ORGANIZATION_ID": "example", "ANTHROPIC_FEDERATION_RULE_ID": "example"}}`,
			[]string{"ANTHROPIC_FEDERATION_RULE_ID"},
		},
		{"the folder of one account", `{"env": {"CLAUDE_CONFIG_DIR": "/srv/acme/claude"}}`, []string{"CLAUDE_CONFIG_DIR"}},
		{"a helper", `{"apiKeyHelper": "~/bin/key.sh"}`, []string{"apiKeyHelper"}},
		{
			"several, among others", "\ufeff" + `{"apiKeyHelper": "x", "env": {"PATH": "x", "CLAUDE_CODE_USE_VERTEX": 1, "ANTHROPIC_API_KEY": "example"}}`,
			[]string{"ANTHROPIC_API_KEY", "CLAUDE_CODE_USE_VERTEX", "apiKeyHelper"},
		},
		{"twice, the last one empty", `{"env": {"ANTHROPIC_API_KEY": "example", "ANTHROPIC_API_KEY": ""}}`, nil},
		{"env twice", `{"env": {}, "env": {"ANTHROPIC_API_KEY": "example"}}`, []string{"ANTHROPIC_API_KEY"}},
		{"none", `{"model": "opus", "env": {"ANTHROPIC_MODEL": "opus", "CLAUDE_CODE_USE_POWERSHELL_TOOL": "1"}}`, nil},
		{
			"what signs nobody in by itself", `{"forceLoginMethod": "console", "env": {"ANTHROPIC_BASE_URL": "https://gateway.example.com",
				"ANTHROPIC_ORGANIZATION_ID": "example", "AWS_BEARER_TOKEN_BEDROCK": "example"}}`, nil,
		},
		{"a provider that is off", `{"env": {"CLAUDE_CODE_USE_BEDROCK": "0", "CLAUDE_CODE_USE_VERTEX": false}}`, nil},
		{"empty ones", `{"apiKeyHelper": "", "env": {"ANTHROPIC_API_KEY": ""}}`, nil},
		{"null", `{"apiKeyHelper": null, "env": {"ANTHROPIC_API_KEY": null}}`, nil},
		{"other case", `{"APIKEYHELPER": "x", "Env": {"ANTHROPIC_API_KEY": "example"}}`, nil},
		{"outside env", `{"ANTHROPIC_API_KEY": "example", "env": {"apiKeyHelper": "x"}}`, nil},
		{"no object", `{"env": ["ANTHROPIC_API_KEY"]}`, nil},
		{"broken", `{"env": {"ANTHROPIC_API_KEY": "example"}`, nil},
		{"no file", "", nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := accountsetup.SharedCredentials([]byte(tt.settings)); !slices.Equal(got, tt.want) {
				t.Errorf("SharedCredentials = %q; want %q", got, tt.want)
			}
		})
	}
}

func TestSharedCredentialsWarning(t *testing.T) {
	const ends = " Every account that gets these settings uses that, and no sign-in of its own. " +
		"To keep the accounts apart, give it to one account only."
	for want, credentials := range map[string][]string{
		"": nil,
		"/srv/acme/settings.json sets ANTHROPIC_API_KEY." + ends:                  {"ANTHROPIC_API_KEY"},
		"/srv/acme/settings.json sets ANTHROPIC_API_KEY and apiKeyHelper." + ends: {"ANTHROPIC_API_KEY", "apiKeyHelper"},
		"/srv/acme/settings.json sets ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN and apiKeyHelper." + ends: {
			"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "apiKeyHelper",
		},
	} {
		if got := accountsetup.SharedCredentialsWarning("/srv/acme/settings.json", credentials); got != want {
			t.Errorf("SharedCredentialsWarning(%q) =\n%s\nwant\n%s", credentials, got, want)
		}
	}
}
