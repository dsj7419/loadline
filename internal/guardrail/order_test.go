package guardrail

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

func TestTracker_AccountOrderIgnoresUsage(t *testing.T) {
	now := time.Date(2026, time.November, 21, 18, 0, 0, 0, time.UTC)
	// The more of a window is used, the sooner it resets, so that an order by
	// the reset shows as well.
	window := func(usedPct float64, length time.Duration) domain.Window {
		return domain.Window{UsedPct: usedPct, ResetsAt: now.Add(time.Duration((1 - usedPct/200) * float64(length)))}
	}
	// An account at a limit works on its credits from the minute before.
	sample := func(w domain.Window) []domain.Sample {
		return []domain.Sample{{At: now.Add(-time.Minute), UsedPct: w.UsedPct, ResetsAt: w.ResetsAt}}
	}

	problems := orderProblems(func(readings map[string]reading) []string {
		cfg := tracker.Config{Location: time.UTC, Accounts: map[domain.ConfigDir]domain.AccountConfig{}}
		state := tracker.Restored{Samples: map[domain.ConfigDir]domain.WindowSamples{}}
		for _, name := range []string{"c", "a", "b"} {
			dir, used := domain.ConfigDir(name), readings[name]
			fiveHour, sevenDay := window(used.fiveHourPct, domain.FiveHourLength), window(used.weeklyPct, domain.SevenDayLength)
			cfg.Accounts[dir] = domain.AccountConfig{Credits: []domain.CreditGrant{{USD: used.creditsUSD, AddedAt: now.Add(-time.Hour)}}}
			state.Accounts = append(state.Accounts, domain.Account{
				Dir: dir, Auth: domain.AuthSubscription, Limits: domain.Limits{FiveHour: &fiveHour, SevenDay: &sevenDay, ObservedAt: now},
			})
			state.Samples[dir] = domain.WindowSamples{FiveHour: sample(fiveHour), SevenDay: sample(sevenDay)}
			state.Usage = append(state.Usage, tracker.UsageRow{
				Minute: now, Dir: dir, Session: "s", Model: "Opus 5.5", CostUSD: used.spentUSD, Requests: 1,
			})
		}
		tr := tracker.New(func() time.Time { return now }, cfg, nil)
		defer tr.Close()
		tr.Restore(state)

		var dirs []string
		for _, account := range tr.Snapshot().Accounts {
			dir := string(account.Dir)
			dirs = append(dirs, dir)
			// An order says nothing unless the view has the usage it ignores.
			if account.FiveHour == nil || account.SevenDay == nil || account.Credits == nil {
				t.Fatalf("account %s shows %+v, want both windows and its credits", dir, account)
			}
			got := reading{
				weeklyPct: account.SevenDay.UsedPct, fiveHourPct: account.FiveHour.UsedPct,
				spentUSD: account.SpendTodayUSD, creditsUSD: account.Credits.BalanceUSD,
			}
			if got != readings[dir] {
				t.Fatalf("account %s shows %+v, want %+v", dir, got, readings[dir])
			}
			if atLimit := max(got.weeklyPct, got.fiveHourPct) >= 100; account.Credits.Active != atLimit {
				t.Fatalf("account %s with %+v is on credits: %v, want %v", dir, got, account.Credits.Active, atLimit)
			}
		}
		return dirs
	})

	for _, problem := range problems {
		t.Error(problem)
	}
}

// reading is what one account has used, and the credits it was given.
type reading struct{ weeklyPct, fiveHourPct, spentUSD, creditsUSD float64 }

// orderProblems has build list the accounts a, b and c for every way of
// sharing out three readings of each kind among them, and reports each list
// in another order.
func orderProblems(build func(map[string]reading) []string) []string {
	accounts := []string{"a", "b", "c"}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	fiveHour, spent, credits := [3]float64{0, 40, 100}, [3]float64{0, 1, 10}, [3]float64{20, 50, 200}

	var problems []string
	// An account at its limit may be treated apart from one that is close.
	for _, weekly := range [][3]float64{{5, 50, 99}, {5, 50, 100}} {
		for i := range len(orders) * len(orders) * len(orders) * len(orders) {
			w, f, s, c := orders[i%6], orders[i/6%6], orders[i/36%6], orders[i/216]
			readings := map[string]reading{}
			for i, account := range accounts {
				readings[account] = reading{weeklyPct: weekly[w[i]], fiveHourPct: fiveHour[f[i]], spentUSD: spent[s[i]], creditsUSD: credits[c[i]]}
			}
			if got := build(readings); !slices.Equal(got, accounts) {
				problems = append(problems, fmt.Sprintf("accounts listed as %v for %+v, want %v whatever they have used", got, readings, accounts))
			}
		}
	}
	return problems
}
