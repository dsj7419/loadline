package tracker

import (
	"maps"
	"math"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// responseClock follows when the newest API response of each process of a
// session came, for each account the process's calls and status lines came
// from. That dates the rate limits its line carries for that account, which
// Claude Code reports from the process's own last response: a process that sits
// idle goes on reporting what it last heard.
//
// A response is dated when its call began. Claude Code takes the rate limits
// from the response's headers, which come as the call begins, but reports them
// only once the call has ended, when the process's API time grows by the whole
// call. So the newest response is the latest of the calls' starts, each call's
// end less its duration, and of the starts the status lines show, each line's
// time less the growth of its process's API time.
//
// A line whose API time grew by several calls is dated too early, since it
// reports what the last of them heard, and earlier still when they ran side by
// side, as subagents' do. That errs toward the readings already held. A reading
// heard after another process's, such as a reset's, then waits for the calls'
// records, or for a line whose own growth dates it after that one. A line is
// never dated before the response its process last heard (see date).
//
// The signal is the line's API time rather than its cost, which stays put for a
// call priced at nothing. A request that is refused at the limit adds to neither,
// and the next line has the new limits all the same. So other limits than in the
// process's last line tell of a response too, which came between the two lines
// (see untold). Until one of these is seen or a call is known, no response is
// known.
//
// While no server runs, nobody learns of a process's responses. So its first line
// after that is compared with the last one a store kept (see ProcessReport). One
// that says the same again has heard nothing since. Any other may have.
//
// One session ID can belong to two live processes at once, as Claude Code keeps
// it when a session is resumed while its first terminal is still open, on the
// same account or another. Each process counts its own API time, and one that
// resumes the session counts on from what the session saved, if anything. So a
// line's API time is judged against the most its own process has reported, and
// a process's first line dates no response. A line names its process by its
// PID, which a later process may take (see started). Lines that name none are
// taken for one process: their API time counts as grown only past the most any
// of them has reported.
//
// A call does not say which process made it, and not always on which account. So
// it waits for the next line on which a process's API time grew, which shows the
// response it brought. A process's first line takes the calls waiting too, and so
// does every line of a process that reports no API time, as nothing else can place
// them.
type responseClock struct {
	// newest is, for each process on each account, when the newest response
	// known there came. A process with none known on an account is absent.
	newest map[processAccount]time.Time
	// unplaced is when the newest call no line has yet placed on an account
	// was made, zero when there is none.
	unplaced time.Time
	// mostAPIDurationMS is, for each process by its PID, the most API time a
	// line of it has reported since the session last ended or the process
	// started. A process with no line seen since is absent.
	mostAPIDurationMS map[int]int64
	// reported is what each process, by its PID, last reported.
	reported map[int]ProcessReport
	// lineAt is when the last line of each process, by its PID, came.
	lineAt map[int]time.Time
	// unseenBy is, for each process by its PID that may have had a response that
	// nothing dates, by when that one came: when the server was back, or the line
	// that told of it.
	unseenBy map[int]time.Time
}

// ProcessReport is what a process of a session last reported in a status line.
type ProcessReport struct {
	Session domain.SessionID
	PID     int
	// APIDurationMS is the most API time the process has reported.
	APIDurationMS int64
	// RespondedAt is the earliest that the newest response known of it can have
	// come, zero when none is known.
	RespondedAt        time.Time
	FiveHour, SevenDay *domain.Window
}

// saysAgain reports whether st, from the process of r, says the same again: its
// API time has not grown, and each window it reports is as it was. Without an API
// time nothing tells.
func (r ProcessReport) saysAgain(st domain.Status) bool {
	return st.APIDurationMS > 0 && st.APIDurationMS == r.APIDurationMS &&
		(st.Limits.FiveHour == nil || sameWindow(st.Limits.FiveHour, r.FiveHour)) &&
		(st.Limits.SevenDay == nil || sameWindow(st.Limits.SevenDay, r.SevenDay))
}

// untold reports whether st, a later line from the process of r, has limits from
// a response that its API time does not tell of: others than r has, with the API
// time as it was. If that has grown, only a limit that is reached can be from a
// later request, which was refused. A window that is left out has reset.
func (r ProcessReport) untold(st domain.Status) bool {
	grew := st.APIDurationMS > r.APIDurationMS
	isNew := func(w, last *domain.Window) bool {
		return w != nil && !sameWindow(w, last) && (!grew || w.AtLimit())
	}
	return isNew(st.Limits.FiveHour, r.FiveHour) || isNew(st.Limits.SevenDay, r.SevenDay)
}

// freshness is when the response behind a reading came: at from, or later but by
// to. Both are the same unless the server cannot have seen each response. They
// are zero when it has seen none.
type freshness struct{ from, to time.Time }

// processAccount is a process of a session, by its PID, zero when unknown,
// on the account in dir.
type processAccount struct {
	pid int
	dir domain.ConfigDir
}

// call notes a call of the session that ended at at, after durationMS, or
// after a time unknown when durationMS is not positive.
func (c *responseClock) call(at time.Time, durationMS int64) {
	if began := domain.StartOf(at, durationMS); began.After(c.unplaced) {
		c.unplaced = began
	}
}

// line notes st, a status line of the session, in a server that took over from an
// earlier one at restoredAt, zero when there was none.
func (c *responseClock) line(st domain.Status, restoredAt time.Time) {
	dir, pid, apiDurationMS, at := st.Dir, st.PID, st.APIDurationMS, st.At
	previous, seen := c.mostAPIDurationMS[pid]
	first, grew := !seen, seen && apiDurationMS > previous
	if first || grew {
		if c.mostAPIDurationMS == nil {
			c.mostAPIDurationMS = make(map[int]int64)
		}
		c.mostAPIDurationMS[pid] = apiDurationMS
	}
	process := processAccount{pid: pid, dir: dir}
	if c.lineAt == nil {
		c.lineAt, c.unseenBy = make(map[int]time.Time), make(map[int]time.Time)
	}
	last, known := c.reported[pid]
	lastAt := c.lineAt[pid]
	c.lineAt[pid] = later(lastAt, at)
	switch {
	case first && last.saysAgain(st):
		c.date(process, last.RespondedAt)
	case known && !at.Before(lastAt) && last.untold(st):
		// A call that ended since can have begun before the last line.
		if apiDurationMS <= last.APIDurationMS {
			c.date(process, lastAt)
		}
		c.unseenBy[pid] = at
	case first:
		c.unseenBy[pid] = restoredAt
	}
	if grew {
		c.date(process, domain.StartOf(at, growth(previous, apiDurationMS)))
	}
	if first || grew || c.mostAPIDurationMS[pid] == 0 {
		c.date(process, c.unplaced)
		c.unplaced = time.Time{}
	}
}

// growth returns how much a count grew from previous to latest, which is
// more than previous, or as much as an int64 holds when it grew by more.
func growth(previous, latest int64) int64 {
	if previous < 0 && latest > math.MaxInt64+previous {
		return math.MaxInt64
	}
	return latest - previous
}

// date notes a response that came at at to process, on its account. A
// process hears its responses in order, so one dated no later than the
// newest known of it changes nothing.
func (c *responseClock) date(process processAccount, at time.Time) {
	if !at.After(c.newest[process]) {
		return
	}
	if c.newest == nil {
		c.newest = make(map[processAccount]time.Time)
	}
	c.newest[process] = at
}

// ended notes that the session has ended. The next line of every process starts
// its count afresh, as a first line does: a process that resumes the session
// counts on from what the session saved, or from nothing, and may take the PID
// of one that has gone. Nothing says which processes outlive the end, so one
// that does loses its next line's news. Calls still waiting for a line are
// dropped, as the next one may come from another process, on another account.
func (c *responseClock) ended() {
	clear(c.mostAPIDurationMS)
	c.unplaced = time.Time{}
}

// started notes that the process pid has started on the session or resumed it.
// What is known of a process that had the PID before is forgotten. That one has
// gone, and may have left no end behind: one killed while another process of
// the session runs does not end it. Lines that name no process are taken for
// one, which no start replaces.
func (c *responseClock) started(pid int) {
	if pid <= 0 {
		return
	}
	delete(c.mostAPIDurationMS, pid)
	delete(c.reported, pid)
	maps.DeleteFunc(c.newest, func(process processAccount, _ time.Time) bool {
		return process.pid == pid
	})
}

// freshAs returns when the newest response of the process pid on the account in
// dir came.
func (c *responseClock) freshAs(dir domain.ConfigDir, pid int) freshness {
	known := c.newest[processAccount{pid: pid, dir: dir}]
	return freshness{from: known, to: later(known, c.unseenBy[pid])}
}

// report returns what the process of st, the line noted last, now reports, and
// whether that is news. A line older than the last one is none. What names no
// process is not kept: nothing would tell whose it was.
func (c *responseClock) report(st domain.Status) (r ProcessReport, news bool) {
	if st.PID <= 0 || st.At.Before(c.lineAt[st.PID]) {
		return ProcessReport{}, false
	}
	r = ProcessReport{
		Session: st.Session, PID: st.PID,
		APIDurationMS: c.mostAPIDurationMS[st.PID], RespondedAt: c.freshAs(st.Dir, st.PID).from,
		FiveHour: st.Limits.FiveHour.Clone(), SevenDay: st.Limits.SevenDay.Clone(),
	}
	last, known := c.reported[st.PID]
	if known && last.APIDurationMS == r.APIDurationMS && sameWindow(last.FiveHour, r.FiveHour) && sameWindow(last.SevenDay, r.SevenDay) {
		return r, false
	}
	c.keep(r)
	return r, true
}

func (c *responseClock) keep(r ProcessReport) {
	if c.reported == nil {
		c.reported = make(map[int]ProcessReport)
	}
	c.reported[r.PID] = r
}

func (c *responseClock) shift(d time.Duration) {
	for process, at := range c.newest {
		c.newest[process] = at.Add(d)
	}
	for pid, at := range c.lineAt {
		c.lineAt[pid] = at.Add(d)
	}
	for pid, at := range c.unseenBy {
		c.unseenBy[pid] = at.Add(d)
	}
	c.unplaced = shifted(c.unplaced, d)
	for pid, r := range c.reported {
		r.RespondedAt = shifted(r.RespondedAt, d)
		c.reported[pid] = r
	}
}

// compareFreshness compares two readings by when the responses behind them came:
// +1 when a is the fresher, -1 when b is, and 0 when they are as fresh or nothing
// tells. A reading whose response is known is the fresher when the other's is
// not: the tracker learns of every response a process gets while it watches the
// session, so a process it knows of none from has had none since its first line.
func compareFreshness(a, b freshness) int {
	switch {
	case a.from.After(b.to):
		return 1
	case b.from.After(a.to):
		return -1
	default:
		return 0
	}
}
