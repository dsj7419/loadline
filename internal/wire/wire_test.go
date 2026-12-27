package wire_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/wire"
)

// This is the one test that repeats every value of the package, on purpose.
// The server and its clients take them all from here, so a slip would be made
// on both sides at once, and every test of the two together would still pass.
// It would show only between two versions: the settings of an installed
// Loadline name the old address, path and header, and its hooks call the old
// paths. So a value here changes only together with a way for what is
// installed to go on working.
func TestValues_StayWhatInstalledVersionsUse(t *testing.T) {
	tests := []struct {
		name string
		got  string
		want string
	}{
		{name: "HookPath", got: wire.HookPath, want: "/ingest/hook"},
		{name: "StatusPath", got: wire.StatusPath, want: "/ingest/status"},
		{name: "LogsPath", got: wire.LogsPath, want: "/v1/logs"},
		{name: "HealthPath", got: wire.HealthPath, want: "/healthz"},
		{name: "SnapshotPath", got: wire.SnapshotPath, want: "/api/snapshot"},
		{name: "EventsPath", got: wire.EventsPath, want: "/api/events"},
		{name: "DiagPath", got: wire.DiagPath, want: "/api/diag"},
		{name: "LoginCodePath", got: wire.LoginCodePath, want: "/api/login-code"},
		{name: "LoginPath", got: wire.LoginPath, want: "/login"},
		{name: "StopPath", got: wire.StopPath, want: "/api/stop"},
		{name: "TokenHeader", got: wire.TokenHeader, want: "X-Loadline-Token"},
		{name: "OTLPHeaderPrefix", got: wire.OTLPHeaderPrefix(), want: "x-loadline-token="},
		// By number: a name such as localhost resolves as the machine's hosts
		// file says, which can point it at an address other machines reach.
		{name: "ListenAddress", got: wire.ListenAddress(8289), want: "127.0.0.1:8289"},
		{name: "ListenAddress of another port", got: wire.ListenAddress(65535), want: "127.0.0.1:65535"},
		{name: "BaseURL", got: wire.BaseURL(8289), want: "http://127.0.0.1:8289"},
		{name: "BaseURL of another port", got: wire.BaseURL(65535), want: "http://127.0.0.1:65535"},
		{name: "LoginURL", got: wire.LoginURL(8289, "0123abcd"), want: "http://127.0.0.1:8289/login?code=0123abcd"},
		{name: "LoginURL of a code that is no login code", got: wire.LoginURL(65535, "a&b=c%"), want: "http://127.0.0.1:65535/login?code=a%26b%3Dc%25"},
	}
	for _, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%s = %q, want %q", tt.name, tt.got, tt.want)
		}
	}

	lists := []struct {
		name string
		got  []string
		want []string
	}{
		{name: "AllowedHosts", got: wire.AllowedHosts(8289), want: []string{"127.0.0.1:8289", "localhost:8289"}},
		{name: "AllowedHosts of another port", got: wire.AllowedHosts(65535), want: []string{"127.0.0.1:65535", "localhost:65535"}},
		{name: "AllowedOrigins", got: wire.AllowedOrigins(8289), want: []string{"http://127.0.0.1:8289", "http://localhost:8289"}},
		{name: "AllowedOrigins of another port", got: wire.AllowedOrigins(65535), want: []string{"http://127.0.0.1:65535", "http://localhost:65535"}},
	}
	for _, tt := range lists {
		if !slices.Equal(tt.got, tt.want) {
			t.Errorf("%s = %q, want %q", tt.name, tt.got, tt.want)
		}
	}
}

func TestIsLoginCode_TakesOnlyLowerCaseHexOfTheRightLength(t *testing.T) {
	const code = "0123456789abcdef0123456789abcdef"
	for name, tt := range map[string]struct {
		code string
		want bool
	}{
		"every digit":          {code: code, want: true},
		"none":                 {code: ""},
		"a digit too few":      {code: code[:31]},
		"a digit too many":     {code: code + "0"},
		"upper case":           {code: strings.ToUpper(code)},
		"just before 0":        {code: code[:31] + "/"},
		"just after 9":         {code: code[:31] + ":"},
		"just before a":        {code: code[:31] + "`"},
		"just after f":         {code: code[:31] + "g"},
		"a letter of 2 bytes":  {code: code[:30] + "é"},
		"a character at start": {code: "&" + code[1:]},
	} {
		t.Run(name, func(t *testing.T) {
			if got := wire.IsLoginCode(tt.code); got != tt.want {
				t.Errorf("IsLoginCode(%q) = %v, want %v", tt.code, got, tt.want)
			}
		})
	}
}
