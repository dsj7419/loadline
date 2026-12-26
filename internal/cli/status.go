package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/termtext"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

const (
	// statusTimeout bounds the status command's request for the snapshot.
	statusTimeout = 5 * time.Second
	// maxSnapshot is the largest snapshot status reads, far more than the
	// sessions of any machine make.
	maxSnapshot = 32 << 20
	// shortIDLength is how much of an unnamed session's ID the table shows.
	shortIDLength = 8
	// absent fills a cell that has nothing to show.
	absent = "-"
)

// runStatusCommand runs the status command for this process. It takes no
// arguments.
func runStatusCommand(ctx context.Context, args []string, stdio IO) int {
	if code, ok := parseFlags(newFlagSet("status", stdio), args); !ok {
		return code
	}
	return RunStatus(ctx, stdio)
}

// RunStatus prints the accounts and sessions the running server sees, as a
// table, and exits 1 with "loadline is not running" when nothing has the
// configured port. When something has it but is no Loadline server, or does
// not answer in time, or when it cannot tell, it exits 1 and says that
// instead.
func RunStatus(ctx context.Context, stdio IO) int {
	paths, err := config.DefaultPaths()
	if err != nil {
		return fail(stdio, err)
	}
	// Without a home directory, Load refuses only a config that names a
	// folder from home, and says so.
	home, _ := os.UserHomeDir()
	cfg, err := loadConfigFile(paths.ConfigFile, home)
	if err != nil {
		return fail(stdio, err)
	}

	client := forward.Client{BaseURL: wire.BaseURL(cfg.Port), HTTP: serverHTTP, HealthTimeout: serverHealthTimeout}
	found := client.AskPort(ctx)
	// Interrupted, the question tells nothing of the port.
	if err := ctx.Err(); err != nil {
		return fail(stdio, askInterruptedError(cfg.Port, err))
	}
	switch {
	case found.IsLoadline:
	case found.IsOther:
		return fail(stdio, takenPortError(cfg.Port))
	case found.IsSilent:
		return fail(stdio, silentPortError(cfg.Port, serverHealthTimeout))
	case found.IsUnclear:
		return fail(stdio, unclearPortError(cfg.Port, serverHealthTimeout))
	default:
		_, _ = io.WriteString(stdio.Err, "loadline is not running\n")
		return exitFailure
	}
	if client.Token, err = token.Ensure(paths.TokenFile); err != nil {
		return fail(stdio, err)
	}
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	body, err := client.Get(ctx, wire.SnapshotPath, maxSnapshot)
	if err != nil {
		return fail(stdio, err)
	}
	var view tracker.View
	if err := json.Unmarshal(body, &view); err != nil {
		return fail(stdio, fmt.Errorf("read the server's snapshot: %w", err))
	}
	return printStdout(stdio, statusTable(view, time.Local))
}

// statusTable lays view out in columns: a row for each session that has not
// ended, under its account, which repeats on each of its rows, and a row for
// each account that has no such session. Reset times are shown in loc.
func statusTable(view tracker.View, loc *time.Location) string {
	var out strings.Builder
	table := tabwriter.NewWriter(&out, 0, 0, 2, ' ', 0)
	row := func(cells ...string) {
		for i, c := range cells {
			cells[i] = termtext.Cell(c)
		}
		// A strings.Builder takes every write.
		_, _ = io.WriteString(table, strings.Join(cells, "\t")+"\n")
	}

	row("ACCOUNT", "WEEK", "RESETS", "SESSION", "STATE", "MODEL", "CTX")
	for _, account := range view.Accounts {
		week, resets := weekCells(account, loc)
		listed := false
		for _, s := range view.Sessions {
			if s.Dir != account.Dir || s.State == domain.StateEnded {
				continue
			}
			row(account.Label, week, resets, sessionCell(s), s.State.String(), orAbsent(s.Model), contextCell(s))
			listed = true
		}
		if !listed {
			row(account.Label, week, resets, absent, absent, absent, absent)
		}
	}
	_ = table.Flush()
	return out.String()
}

// weekCells are the account's seven-day usage and when it resets.
func weekCells(account tracker.AccountView, loc *time.Location) (week, resets string) {
	window := account.SevenDay
	if window == nil {
		return absent, absent
	}
	week = fmt.Sprintf("%.0f%%", window.UsedPct)
	resetsAt := time.Time(window.ResetsAt)
	if resetsAt.IsZero() {
		return week, absent
	}
	return week, resetsAt.In(loc).Format("Mon 15:04")
}

// sessionCell names the session, or shows the start of its ID when it has
// no name.
func sessionCell(s tracker.SessionView) string {
	if s.Name != "" {
		return s.Name
	}
	id := string(s.ID)
	if len(id) > shortIDLength {
		return id[:shortIDLength]
	}
	return orAbsent(id)
}

func contextCell(s tracker.SessionView) string {
	if s.ContextPct <= 0 {
		return absent
	}
	return fmt.Sprintf("%.0f%%", s.ContextPct)
}

func orAbsent(s string) string {
	if s == "" {
		return absent
	}
	return s
}
