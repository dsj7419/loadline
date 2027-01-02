package domain

import (
	"fmt"
	"math"
	"time"
)

// AuthKind is how an account signs in to Claude Code.
type AuthKind uint8

const (
	// AuthUnknown is an account whose sign-in has not been determined.
	AuthUnknown AuthKind = iota
	// AuthSubscription is a Claude subscription (Pro, Max, Team or Enterprise).
	AuthSubscription
	// AuthAPIKey is an API key, billed per token.
	AuthAPIKey
	// AuthThirdParty is a cloud provider such as Bedrock or Vertex.
	AuthThirdParty
)

var authKindNames = [...]string{
	AuthUnknown:      "unknown",
	AuthSubscription: "subscription",
	AuthAPIKey:       "api_key",
	AuthThirdParty:   "third_party",
}

// String returns the kind's text form, or AuthKind(n) for a value outside the
// defined kinds.
func (k AuthKind) String() string {
	if int(k) < len(authKindNames) {
		return authKindNames[k]
	}
	return fmt.Sprintf("AuthKind(%d)", k)
}

// MarshalText implements encoding.TextMarshaler. It refuses a value outside
// the defined kinds, which could not be read back.
func (k AuthKind) MarshalText() ([]byte, error) {
	if int(k) >= len(authKindNames) {
		return nil, fmt.Errorf("unknown auth kind %d", k)
	}
	return []byte(authKindNames[k]), nil
}

// UnmarshalText implements encoding.TextUnmarshaler. Unknown text is an
// error and leaves k unchanged.
func (k *AuthKind) UnmarshalText(text []byte) error {
	for kind := AuthKind(0); int(kind) < len(authKindNames); kind++ {
		if authKindNames[kind] == string(text) {
			*k = kind
			return nil
		}
	}
	return fmt.Errorf("unknown auth kind %q", text)
}

// Account is one Claude Code configuration directory and who it belongs to.
type Account struct {
	Dir                     ConfigDir
	Label, Email, Plan, Org string
	Auth                    AuthKind
	Limits                  Limits
	// FreshAs is when the response behind each window of Limits came, at the
	// latest. It is zero where no response is known.
	FreshAs WindowTimes
	// AheadSince is since when the usage of each window of Limits has been on pace
	// to reach the limit before the window resets, short gaps aside. It is zero
	// where it is not.
	AheadSince WindowTimes
	Spend      SpendReport
	ProbedAt   time.Time
}

// LimitWindow names one of an account's rate-limit windows.
type LimitWindow string

// The windows of a subscription.
const (
	FiveHourWindow LimitWindow = "five_hour"
	SevenDayWindow LimitWindow = "seven_day"
)

// WindowTimes is a time for each of an account's rate-limit windows.
type WindowTimes struct{ FiveHour, SevenDay time.Time }

// AccountConfig is what the user's config says of an account. A field at its
// zero value says nothing.
type AccountConfig struct {
	Label string
	// Purpose says what the account is for, in the user's words.
	Purpose string
	// Plan is shown in place of the plan the account reports. Everything
	// else, the history included, keeps the reported one.
	Plan string
	// BudgetUSD is the daily budget.
	BudgetUSD float64
	Credits   []CreditGrant
}

// APIRequest is one model call, as an OpenTelemetry api_request log event
// reports it. It carries token counts, cost and duration, never content.
type APIRequest struct {
	// At is when the call ended, which is when Claude Code logs it.
	At      time.Time
	Session SessionID
	Email   string
	Model   string

	Input, Output, CacheRead, CacheWrite int64
	CostUSD                              float64
	// DurationMS is how long the call took, zero when unknown, so the call
	// began DurationMS before At.
	DurationMS int64

	// Check marks a request that Claude Code made by itself, to look at the
	// account's quota, a model or an API key. What it used counts, but it is no
	// request of the user's.
	Check bool
	// Failed marks a call whose reply broke off.
	Failed bool
}

// Requests returns how many requests of the user's r counts as.
func (r APIRequest) Requests() int {
	if r.Check {
		return 0
	}
	return 1
}

// SignOfCredits reports whether r, made at a plan limit, shows its account to
// be on usage credits. A check may be answered without them, and a reply that
// broke off proves nothing.
func (r APIRequest) SignOfCredits() bool {
	return !r.Check && !r.Failed
}

// StartOf returns when the calls that took durationMS in all, and ended at
// end, began. A garbled count dates them no later than end, since one that is
// not positive says nothing of when they began, and no earlier than the
// longest time.Duration before end.
func StartOf(end time.Time, durationMS int64) time.Time {
	if durationMS <= 0 {
		return end
	}
	durationMS = min(durationMS, int64(math.MaxInt64/time.Millisecond))
	return end.Add(-time.Duration(durationMS) * time.Millisecond)
}
