package datadir

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strconv"
	"time"
)

// eventName is the name of a spooled event's file: when it happened, in
// nanoseconds since 1970, and 8 random hexadecimal digits, which keep two
// events of the same nanosecond apart.
var eventName = regexp.MustCompile(`^(0|[1-9][0-9]*)-[0-9a-f]{8}\.json$`)

// NewEventName returns a name for the file of an event that happened at at.
func NewEventName(at time.Time) (string, error) {
	random := make([]byte, 4)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	// An event time before 1970, which only a broken clock gives, sorts
	// first rather than making a name that no drain would read.
	stamp := max(at.UnixNano(), 0)
	return strconv.FormatInt(stamp, 10) + "-" + hex.EncodeToString(random) + ".json", nil
}

// ParseEventName returns the time in a name that NewEventName can give, and
// false for any other.
func ParseEventName(name string) (at int64, ok bool) {
	parts := eventName.FindStringSubmatch(name)
	if parts == nil {
		return 0, false
	}
	at, err := strconv.ParseInt(parts[1], 10, 64)
	return at, err == nil
}

func isEventName(name string) bool {
	_, ok := ParseEventName(name)
	return ok
}
