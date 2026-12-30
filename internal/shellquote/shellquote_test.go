package shellquote_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/shellquote"
)

func TestPOSIX(t *testing.T) {
	for s, want := range map[string]string{
		"/opt/loadline":     `'/opt/loadline'`,
		"":                  `''`,
		"/srv/shared tools": `'/srv/shared tools'`,
		"it's":              `'it'\''s'`,
		"'a''b'":            `''\''a'\'''\''b'\'''`,
		"$(x)":              `'$(x)'`,
		"`x`":               "'`x`'",
		`"x"`:               `'"x"'`,
		`a\b\`:              `'a\b\'`,
		"%PATH%":            `'%PATH%'`,
		"\u2018a\u2019":     "'\u2018a\u2019'",
		"\u00e9 \U0001F600": "'\u00e9 \U0001F600'",
	} {
		if got := shellquote.POSIX(s); got != want {
			t.Errorf("POSIX(%q) = %s, want %s", s, got, want)
		}
	}
}
