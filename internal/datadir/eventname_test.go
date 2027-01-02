package datadir_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
)

func TestNewEventName_SaysWhenTheEventHappened(t *testing.T) {
	for at, want := range map[time.Time]string{
		time.Unix(0, 1_795_284_001_123_456_700): "1795284001123456700-",
		time.Unix(0, math.MaxInt64):             "9223372036854775807-",
		time.Unix(0, 0):                         "0-",
		time.Unix(-5, 0):                        "0-",
	} {
		name, err := datadir.NewEventName(at)
		if err != nil {
			t.Fatal(err)
		}

		stamp, ok := datadir.ParseEventName(name)

		if !ok || !strings.HasPrefix(name, want) || stamp != max(at.UnixNano(), 0) {
			t.Errorf("an event at %s is named %s, read as %d (%t); want %s and that time", at, name, stamp, ok, want)
		}
	}
}

// Whoever takes a file for an event may drop it or send it on, so a name that
// Loadline never gives one is no event's.
func TestParseEventName_TakesNoOtherName(t *testing.T) {
	for _, name := range []string{
		"", ".json", "-0000000a.json", "1.json", "1-.json", "1-0000000a", "1-0000000a_json", "1-0000000a.json.tmp", "1-0000000a.JSON", "1-0000000a.json\n",
		"+1-0000000a.json", "-1-0000000a.json", " 1-0000000a.json", "1_0-0000000a.json", "0x1-0000000a.json", "x-0000000a.json",
		"9223372036854775808-0000000a.json", "007-0000000a.json", "00-0000000a.json",
		"1-000000a.json", "1-00000000a.json", "1-0000000A.json", "1-0000000g.json", "1-0000-00a.json", "1-0000000a-.json",
	} {
		if at, ok := datadir.ParseEventName(name); ok {
			t.Errorf("ParseEventName(%q) = %d, want it refused", name, at)
		}
	}
}
