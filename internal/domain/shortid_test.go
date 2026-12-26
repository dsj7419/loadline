package domain_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

func TestShortSessionID(t *testing.T) {
	for id, want := range map[domain.SessionID]string{
		"":                          "",
		"s1":                        "s1",
		"0f3c9a7e-1b2d":             "0f3c9a7e",
		"\u4e16\u4e16\u4e16-abcdef": "\u4e16\u4e16\u4e16-abcd",
	} {
		if got := domain.ShortSessionID(id); got != want {
			t.Errorf("ShortSessionID(%q) = %q, want %q", id, got, want)
		}
	}
}
