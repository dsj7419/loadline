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

	problems := orderProblems(func(readings map[string]reading) []string {
		state := tracker.Restored{}
		for _, dir := range []string{"c", "a", "b"} {
			state.Accounts = append(state.Accounts, domain.Account{
				Dir: domain.ConfigDir(dir),
				Limits: domain.Limits{
					SevenDay:   &domain.Window{UsedPct: readings[dir].weeklyPct, ResetsAt: now.Add(48 * time.Hour)},
					ObservedAt: now,
				},
			})
			state.Usage = append(state.Usage, tracker.UsageRow{
				Minute: now, Dir: domain.ConfigDir(dir), Session: "s", Model: "Opus 5.5", CostUSD: readings[dir].spentUSD, Requests: 1,
			})
		}
		tr := tracker.New(func() time.Time { return now }, tracker.Config{Location: time.UTC}, nil)
		defer tr.Close()
		tr.Restore(state)

		var dirs []string
		for _, account := range tr.Snapshot().Accounts {
			dir := string(account.Dir)
			dirs = append(dirs, dir)
			// An order says nothing unless the view has the usage it ignores.
			if account.SevenDay == nil || account.SevenDay.UsedPct != readings[dir].weeklyPct || account.SpendTodayUSD != readings[dir].spentUSD {
				t.Fatalf("account %s shows the weekly window %+v and $%v today, want %+v", dir, account.SevenDay, account.SpendTodayUSD, readings[dir])
			}
		}
		return dirs
	})

	for _, problem := range problems {
		t.Error(problem)
	}
}

// reading is what one account has used.
type reading struct{ weeklyPct, spentUSD float64 }

// orderProblems has build list the accounts a, b and c for every way of
// sharing out three weekly percentages and three amounts spent among them,
// and reports each list in another order.
func orderProblems(build func(map[string]reading) []string) []string {
	accounts := []string{"a", "b", "c"}
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	weekly, spent := [3]float64{5, 50, 99}, [3]float64{0, 1, 10}

	var problems []string
	for _, w := range orders {
		for _, s := range orders {
			readings := map[string]reading{}
			for i, account := range accounts {
				readings[account] = reading{weeklyPct: weekly[w[i]], spentUSD: spent[s[i]]}
			}
			if got := build(readings); !slices.Equal(got, accounts) {
				problems = append(problems, fmt.Sprintf("accounts listed as %v for %+v, want %v whatever they have used", got, readings, accounts))
			}
		}
	}
	return problems
}
