package domain_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/domain"
)

// A session ID is normally hexadecimal, but nothing guarantees it, and a cut
// made at a byte offset can fall inside a multi-byte rune and leave a broken
// character. ShortSessionID counts runes, so the first shortIDLength runes
// come through whole.
func TestShortSessionID_CutsByRunesNotBytes(t *testing.T) {
	// Each of these runes is three bytes in UTF-8, so a byte-based cut at
	// eight would split the third rune and keep two whole.
	id := domain.SessionID(strings.Repeat("\u4e16", 10))

	got := domain.ShortSessionID(id)

	if want := strings.Repeat("\u4e16", 8); got != want {
		t.Errorf("ShortSessionID(%q) = %q, want the first eight runes %q", id, got, want)
	}
	if !utf8.ValidString(got) {
		t.Errorf("ShortSessionID split a multi-byte rune: %q is not valid UTF-8", got)
	}
}

// An ID of fewer runes than the cut is returned whole.
func TestShortSessionID_KeepsAShortIDWhole(t *testing.T) {
	if got := domain.ShortSessionID("s1"); got != "s1" {
		t.Errorf("ShortSessionID(%q) = %q, want it unchanged", "s1", got)
	}
}
