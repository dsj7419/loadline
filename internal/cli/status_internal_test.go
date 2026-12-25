package cli

import (
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// A session's name is whatever its user typed. Printed raw, a newline would
// forge a row and an escape sequence would drive the terminal.
func TestStatusTable_PrintsNoControlCharacters(t *testing.T) {
	view := tracker.View{
		Accounts: []tracker.AccountView{{Dir: "/a", Label: "Main\tB"}},
		Sessions: []tracker.SessionView{{
			Dir: "/a", ID: "s1", Name: "evil\x1b[2J\nB  -  -  forged", State: domain.StateWorking,
			Model: "Opus\u0085 5.5",
		}},
	}

	got := statusTable(view, time.UTC)

	if strings.ContainsFunc(strings.ReplaceAll(got, "\n", ""), func(r rune) bool { return r < 0x20 || r == 0x7f || r == 0x85 }) {
		t.Errorf("table holds control characters: %q", got)
	}
	if lines := strings.Count(got, "\n"); lines != 2 {
		t.Errorf("table has %d lines, want the header and one row:\n%s", lines, got)
	}
}

// A format character prints nothing but changes how the text around it
// shows: U+202E turns the rest of the line around, so a name can pass for
// another.
func TestStatusTable_PrintsNoFormatCharacters(t *testing.T) {
	view := tracker.View{
		Accounts: []tracker.AccountView{{Dir: "/a", Label: "Ma\u200bin"}},
		Sessions: []tracker.SessionView{{
			Dir: "/a", ID: "s1", Name: "safe\u202egnp.exe\u2066x\ufeff", State: domain.StateIdle,
		}},
	}

	got := statusTable(view, time.UTC)

	if strings.ContainsFunc(got, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) {
		t.Errorf("table holds format characters: %q", got)
	}
	if !strings.Contains(got, "Main ") || !strings.Contains(got, "safegnp.exex ") {
		t.Errorf("table:\n%s\nwant the names with their format characters taken out", got)
	}
}

// The two zero-width joiners hold an emoji of several together and belong to
// the spelling of ordinary words in Persian and in scripts of India.
func TestStatusTable_KeepsJoiners(t *testing.T) {
	emoji, word := "\U0001f468\u200d\U0001f469\u200d\U0001f467", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"
	view := tracker.View{Accounts: []tracker.AccountView{{Dir: "/a", Label: emoji}, {Dir: "/b", Label: word}}}

	got := statusTable(view, time.UTC)

	if !strings.Contains(got, "\n"+emoji+" ") || !strings.Contains(got, "\n"+word+" ") {
		t.Errorf("table:\n%+q\nwant the labels as they are, %+q and %+q", got, emoji, word)
	}
}

// The accounts stay in the view's order, which says nothing of what each has
// used.
func TestStatusTable_KeepsTheViewsAccountOrder(t *testing.T) {
	view := tracker.View{Accounts: []tracker.AccountView{
		{Dir: "/a", Label: "Main", SevenDay: &tracker.WindowView{UsedPct: 99}},
		{Dir: "/b", Label: "B", SevenDay: &tracker.WindowView{UsedPct: 5}},
		{Dir: "/c", Label: "Work", SevenDay: &tracker.WindowView{UsedPct: 50}},
	}}

	got := statusTable(view, time.UTC)

	want := "ACCOUNT  WEEK  RESETS  SESSION  STATE  MODEL  CTX\n" +
		"Main     99%   -       -        -      -      -\n" +
		"B        5%    -       -        -      -      -\n" +
		"Work     50%   -       -        -      -      -\n"
	if got != want {
		t.Errorf("table:\n%s\nwant:\n%s", got, want)
	}
}

func TestStatusTable_ShowsAWindowWithoutAResetTime(t *testing.T) {
	view := tracker.View{
		Accounts: []tracker.AccountView{{Dir: "/a", Label: "Main", SevenDay: &tracker.WindowView{UsedPct: 41.6}}},
	}

	got := statusTable(view, time.UTC)

	want := "ACCOUNT  WEEK  RESETS  SESSION  STATE  MODEL  CTX\n" +
		"Main     42%   -       -        -      -      -\n"
	if got != want {
		t.Errorf("table:\n%s\nwant:\n%s", got, want)
	}
}
