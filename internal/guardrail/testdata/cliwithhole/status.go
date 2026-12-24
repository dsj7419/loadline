package cli

import "github.com/dsj7419/loadline/internal/tracker"

type report struct{ view tracker.View }

func runStatus() int { return report{}.render() }

func (r report) render() int { return len(r.view.Accounts) }

func weekly() float64 { return tracker.View{}.Accounts[0].SevenDay.UsedPct }
