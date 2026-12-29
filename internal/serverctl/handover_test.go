package serverctl_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
	"github.com/dsj7419/loadline/internal/serverlock"
)

func TestHandover_DecidesWhichServerStops(t *testing.T) {
	const installed, earlier, malformed = "0.2.0", "0.1.1", "0.1.1\x1b[2K"
	var (
		holder       = &serverlock.Holder{Port: configured, PID: 1}
		givenThePort = &serverlock.Holder{Port: configured, PID: 1, PortGiven: true}
		onOldPort    = &serverlock.Holder{Port: elsewhere, PID: 1}
		onChosenPort = &serverlock.Holder{Port: elsewhere, PID: 1, PortGiven: true}
		nothing      = serverclient.PortAnswer{}
		foreign      = serverclient.PortAnswer{IsOther: true}
		silent       = serverclient.PortAnswer{IsSilent: true}
		unclear      = serverclient.PortAnswer{IsUnclear: true}
	)
	server := func(version string) serverclient.PortAnswer {
		return serverclient.PortAnswer{IsLoadline: true, Server: serverclient.Info{Version: version}}
	}
	demo := func(version string) serverclient.PortAnswer {
		return serverclient.PortAnswer{IsLoadline: true, Server: serverclient.Info{Version: version, Demo: true}}
	}
	for name, tt := range map[string]struct {
		holder   *serverlock.Holder
		answer   serverclient.PortAnswer
		replaced bool
		want     serverctl.Decision
	}{
		"nobody runs":                                   {answer: nothing, want: serverctl.NothingToStop},
		"another program has the port":                  {answer: foreign, want: serverctl.NothingToStop},
		"what has the port is silent":                   {answer: silent, want: serverctl.NothingToStop},
		"no connection to the port comes about":         {answer: unclear, want: serverctl.NothingToStop},
		"the installed version runs":                    {holder: holder, answer: server(installed), want: serverctl.NothingToStop},
		"the installed version runs, without a lock":    {answer: server(installed), want: serverctl.NothingToStop},
		"a demo of another version runs":                {answer: demo(earlier), want: serverctl.NothingToStop},
		"a demo runs while the port's server stops":     {holder: holder, answer: demo(earlier), want: serverctl.NothingToStop},
		"the holder on the port is silent":              {holder: holder, answer: silent, want: serverctl.NothingToStop},
		"the port changed, and nothing has the new one": {holder: onOldPort, answer: nothing, want: serverctl.MoveHolder},
		"the port changed, and the new one is silent":   {holder: onOldPort, answer: silent, want: serverctl.MoveHolder},
		"the port changed, and nothing connects":        {holder: onOldPort, answer: unclear, want: serverctl.MoveHolder},
		"the port and the binary changed":               {holder: onOldPort, answer: nothing, replaced: true, want: serverctl.MoveHolder},
		"the holder is of an earlier version":           {holder: holder, answer: server(earlier), want: serverctl.StopHolder},
		"the holder was given the configured port":      {holder: givenThePort, answer: server(earlier), want: serverctl.StopHolder},
		"the holder ran the replaced binary":            {holder: holder, answer: server(earlier), replaced: true, want: serverctl.StopHolder},
		"replaced, and nothing answers":                 {answer: nothing, replaced: true, want: serverctl.StopAny},
		"replaced, and another program has the port":    {answer: foreign, replaced: true, want: serverctl.StopAny},
		"replaced, and what has the port is silent":     {answer: silent, replaced: true, want: serverctl.StopAny},
		"replaced, and no connection comes about":       {answer: unclear, replaced: true, want: serverctl.StopAny},
		"replaced, and a demo has the port":             {answer: demo(installed), replaced: true, want: serverctl.StopAny},
		"replaced by the same version":                  {holder: holder, answer: server(installed), replaced: true, want: serverctl.StopAny},
		"replaced, and no holder is known":              {answer: server(earlier), replaced: true, want: serverctl.StopAny},
		"replaced, and the holder's version is no such": {holder: holder, answer: server(malformed), replaced: true, want: serverctl.StopAny},
		"the holder was given its port":                 {holder: onChosenPort, answer: nothing, want: serverctl.PortChosen},
		"given its port, and a server has this one":     {holder: onChosenPort, answer: server(earlier), want: serverctl.PortChosen},
		"given its port, and a program has this one":    {holder: onChosenPort, answer: foreign, want: serverctl.PortChosen},
		"given its port, and the binary changed":        {holder: onChosenPort, answer: nothing, replaced: true, want: serverctl.PortChosen},
		"the port changed to a server's":                {holder: onOldPort, answer: server(earlier), want: serverctl.PortServed},
		"the port changed to a demo's":                  {holder: onOldPort, answer: demo(installed), want: serverctl.PortServed},
		"the port changed to a server's, and replaced":  {holder: onOldPort, answer: server(installed), replaced: true, want: serverctl.PortServed},
		"the port changed to another program's":         {holder: onOldPort, answer: foreign, want: serverctl.PortForeign},
		"to another program's, and the binary changed":  {holder: onOldPort, answer: foreign, replaced: true, want: serverctl.PortForeign},
		"an earlier version runs, and no holder is":     {answer: server(earlier), want: serverctl.NotKnownOurs},
		"the holder's version is none of Loadline's":    {holder: holder, answer: server(malformed), want: serverctl.NotKnownOurs},
		"the holder names no version":                   {holder: holder, answer: server(""), want: serverctl.NotKnownOurs},
	} {
		t.Run(name, func(t *testing.T) {
			h := serverctl.Handover{Port: configured, Version: installed, Replaced: tt.replaced, Answer: tt.answer, Holder: tt.holder}

			if got := h.Decide(); got != tt.want {
				t.Errorf("Decide() = %d, want %d", got, tt.want)
			}
		})
	}
}
