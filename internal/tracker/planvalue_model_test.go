package tracker_test

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// valueModel works the value per percent out anew each time it is asked, from
// everything heard so far. The tracker keeps running totals instead.
type valueModel struct {
	// first and latest are the readings the count runs between.
	first, latest modelReading
	taken         []modelReading
	calls         []modelCall
	// samples are the readings that say when the account was on credits.
	samples domain.WindowSamples
}

type modelReading struct {
	domain.Sample
	// cameAt is when the response behind it came, zero when unknown.
	cameAt time.Time
}

type modelCall struct {
	session      domain.SessionID
	began, ended time.Time
	costUSD      float64
	onCredits    bool
}

func (m *valueModel) hear(c modelCall, now time.Time) {
	for _, span := range domain.OnCreditsSpans(m.samples, now) {
		if !c.began.Before(span.From) && (span.To.IsZero() || c.began.Before(span.To)) {
			c.onCredits = true
		}
	}
	m.calls = append(m.calls, c)
}

func (m *valueModel) read(r modelReading) {
	none := m.first.At.IsZero()
	switch {
	case r.cameAt.IsZero():
	case none || (!r.ResetsAt.Equal(m.first.ResetsAt) && r.cameAt.After(m.latest.At)):
		passed := slices.ContainsFunc(m.taken, func(o modelReading) bool {
			return o.ResetsAt.Equal(r.ResetsAt) && o.UsedPct > r.UsedPct && !o.At.Before(r.cameAt)
		})
		if !passed {
			m.first, m.latest = r, r
		}
	case !r.ResetsAt.Equal(m.first.ResetsAt) || !r.cameAt.After(m.latest.cameAt):
	case r.UsedPct >= m.latest.UsedPct:
		m.latest = r
	case r.cameAt.After(m.latest.At):
		m.first, m.latest = r, r
	}
	m.taken = append(m.taken, r)
}

func (m *valueModel) value(now time.Time) (usd float64, ok bool) {
	spent := 0.0
	for _, c := range m.calls {
		if !c.onCredits && c.began.Before(m.first.ResetsAt) && c.ended.After(m.first.At) && !c.ended.After(m.latest.At) {
			spent += c.costUSD
		}
	}
	points := m.latest.UsedPct - m.first.UsedPct
	if m.first.At.IsZero() || !m.first.ResetsAt.After(now) || points < 5 || spent == 0 {
		return 0, false
	}
	return spent / points, true
}

// modelEvent is a call's record or a status line, as it arrives.
type modelEvent struct {
	at   time.Time
	call *domain.APIRequest
	line *domain.Status
}

// modelSession plays one session's calls, one after another, over a week and a
// half that uses the account's windows as usage says. A call's record comes up
// to five seconds after it ends, sometimes twice, and a session with lines
// draws one or more a moment after, with the usage as the call began.
func modelSession(rng *rand.Rand, id domain.SessionID, pid int, usage func(time.Time) (fiveHour, sevenDay *domain.Window)) []modelEvent {
	var events []modelEvent
	var apiMS int64 = 1
	for now := t0; now.Before(t0.Add(10 * 24 * time.Hour)); {
		began := now.Add(time.Duration(1+rng.IntN(9_000_000)) * time.Millisecond)
		took := time.Duration(1000+rng.IntN(600_000)) * time.Millisecond
		now = began.Add(took)
		r := request(now, id, "Opus 5.5", float64(rng.IntN(8))/4)
		r.DurationMS = took.Milliseconds()
		apiMS += r.DurationMS
		events = append(events, modelEvent{at: now.Add(time.Duration(rng.IntN(5000)) * time.Millisecond), call: &r})
		if pid == 0 {
			continue
		}
		fiveHour, sevenDay := usage(began)
		if rng.IntN(10) == 0 {
			sevenDay = nil
		}
		for range 1 + rng.IntN(3) {
			now = now.Add(time.Duration(100+rng.IntN(2000)) * time.Millisecond)
			st := withWindows(domain.Status{At: now, Dir: dirA, Session: id, PID: pid, APIDurationMS: apiMS, Limits: domain.Limits{ObservedAt: now}}, fiveHour, sevenDay)
			events = append(events, modelEvent{at: now, line: &st})
		}
	}
	return events
}

// modelUsage is how an account's windows fill: by some points an hour, back to
// nothing at each reset, and at times before it.
func modelUsage(rng *rand.Rand, perHour int, withFiveHour bool) func(time.Time) (fiveHour, sevenDay *domain.Window) {
	const hours = 24 * 12
	weekLater := t0.Add(time.Duration(24+rng.IntN(96)) * time.Hour)
	var weekly, resets [hours]float64
	pct := 0.0
	for h := range hours {
		pct = min(100, pct+float64(rng.IntN(perHour)))
		if rng.IntN(60) == 0 {
			pct = 0
		}
		if at := t0.Add(time.Duration(h) * time.Hour); !at.Before(weekLater.Add(time.Duration(resets[max(0, h-1)]) * 7 * 24 * time.Hour)) {
			pct, resets[h] = 0, resets[max(0, h-1)]+1
		} else {
			resets[h] = resets[max(0, h-1)]
		}
		weekly[h] = pct
	}
	return func(at time.Time) (fiveHour, sevenDay *domain.Window) {
		h := int(at.Sub(t0) / time.Hour)
		sevenDay = window(weekly[h], weekLater.Add(time.Duration(resets[h])*7*24*time.Hour))
		if withFiveHour {
			fiveHour = window(float64(min(100, h%5*30)), t0.Add(time.Duration(h/5*5+5)*time.Hour))
		}
		return fiveHour, sevenDay
	}
}

func TestTracker_ValuePerPctAgreesWithASeparateModel(t *testing.T) {
	for name, tt := range map[string]struct {
		withLines int
		silent    int
		perHour   int
		onCredits bool
	}{
		"one session, with stretches on credits":   {withLines: 1, perHour: 6, onCredits: true},
		"one session beside one without a line":    {withLines: 1, silent: 1, perHour: 2},
		"three sessions beside one without a line": {withLines: 3, silent: 1, perHour: 2},
	} {
		t.Run(name, func(t *testing.T) {
			shown, began, onCredits := 0, 0, 0
			for seed := range uint64(20) {
				rng := rand.New(rand.NewPCG(seed, 3)) //nolint:gosec // G404: a seed that repeats is the point
				w := newWeek(t, tracker.Config{})
				usage := modelUsage(rng, tt.perHour, tt.onCredits)
				var events []modelEvent
				for i := range tt.withLines + tt.silent {
					id, pid := domain.SessionID(string(rune('a'+i))), i+1
					w.tr.Apply(domain.Hook{At: t0, Dir: dirA, Session: id, PID: pid, Name: "SessionStart"})
					if i >= tt.withLines {
						pid = 0
					}
					events = append(events, modelSession(rng, id, pid, usage)...)
				}
				slices.SortStableFunc(events, func(a, b modelEvent) int { return cmp.Compare(a.at.UnixMilli(), b.at.UnixMilli()) })

				m := &valueModel{}
				cameAt, apiMS := map[domain.SessionID]time.Time{}, map[domain.SessionID]int64{}
				later := func(id domain.SessionID, at time.Time) {
					if at.After(cameAt[id]) {
						cameAt[id] = at
					}
				}
				for i, e := range events {
					w.clock.Set(e.at)
					if e.call != nil {
						w.tr.RecordAPI(*e.call)
						m.hear(modelCall{session: e.call.Session, began: domain.StartOf(e.call.At, e.call.DurationMS), ended: e.call.At, costUSD: e.call.CostUSD}, e.at)
					} else {
						st := e.line
						w.tr.Apply(*st)
						// A line that shows more API time dates its response, and so
						// does the record of a call.
						if before, seen := apiMS[st.Session]; seen && st.APIDurationMS > before {
							later(st.Session, st.At.Add(-time.Duration(st.APIDurationMS-before)*time.Millisecond))
						}
						if apiMS[st.Session] != st.APIDurationMS {
							for _, c := range m.calls {
								if c.session == st.Session {
									later(st.Session, c.began)
								}
							}
						}
						apiMS[st.Session] = st.APIDurationMS
						if five := st.Limits.FiveHour; five != nil {
							m.samples.FiveHour = append(m.samples.FiveHour, domain.Sample{At: st.At, UsedPct: five.UsedPct, ResetsAt: five.ResetsAt})
						}
						if week := st.Limits.SevenDay; week != nil {
							sample := domain.Sample{At: st.At, UsedPct: week.UsedPct, ResetsAt: week.ResetsAt}
							before := m.first
							m.read(modelReading{sample, cameAt[st.Session]})
							if m.first != before {
								began++
							}
							if tt.onCredits {
								m.samples.SevenDay = append(m.samples.SevenDay, sample)
							}
						}
					}

					want, ok := m.value(e.at)
					got := w.value()
					if ok {
						shown++
					}
					if ok != (got != nil) || (ok && (math.Abs(got.USD-want) > 1e-9 || !time.Time(got.Since).Equal(m.first.At))) {
						t.Fatalf("seed %d, event %d of %d: the view shows %+v, want $%v, shown: %v, between %+v and %+v", seed, i, len(events), got, want, ok, m.first, m.latest)
					}
				}
				for _, c := range m.calls {
					if c.onCredits {
						onCredits++
					}
				}
			}
			if shown == 0 || began < 40 || (onCredits > 0) != tt.onCredits {
				t.Errorf("a value was shown %d times, the count began %d times and %d calls were on credits: too little to compare", shown, began, onCredits)
			}
			t.Logf("a value shown %d times, the count begun %d times, %d calls on credits", shown, began, onCredits)
		})
	}
}
