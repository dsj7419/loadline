// Package tracker owns Loadline's live state. It folds hook, poll, status
// line and model-call events into sessions and accounts, derives usage,
// projections, shares and alerts from them, and publishes the result as
// Views.
package tracker

import (
	"cmp"
	"iter"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/projectmap"
)

const (
	// shareWindow is how far back a session's share of its account's spend
	// looks. The page calls it the last hour.
	shareWindow = time.Hour
	// finishedKeep is how long a session is shown after it was parked, ended,
	// or failed and left no process.
	finishedKeep = 24 * time.Hour
	// MaxTimeline is how many state changes each session keeps, and how many
	// of them the history gives back after a restart.
	MaxTimeline = 50
	// clearLinkWindow is how close the start of a session must come to the
	// /clear that ended its predecessor in the same process.
	clearLinkWindow = 10 * time.Second
	endReasonClear  = "clear"
)

// Clock returns the current time.
type Clock func() time.Time

// Config holds what the tracker needs to know beyond the events.
type Config struct {
	// Accounts is what the config says of each account, keyed by normalized
	// config dir.
	Accounts map[domain.ConfigDir]domain.AccountConfig
	// Projects says which account a project folder belongs to. The view shows
	// that beside each session, and nothing else depends on it. Nil assigns
	// no folder.
	Projects *projectmap.Map
	// PhysicalPath returns the path that the folder at path really has, with
	// every link on the way followed. A session's folder belongs to the account
	// that its physical path is assigned to, or else the path Claude Code
	// reported. It may take its time, or never return: the tracker calls it on
	// a goroutine of its own, and not again for a folder while a call for it is
	// under way. Nil leaves it at the reported paths.
	PhysicalPath func(path string) (string, error)
	// HistoryDays is how many days back usage totals and credit estimates
	// count. The server sets it to the days its history keeps, so a tracker
	// restored from the history counts what one that ran on does. It is at
	// most 30, the days the view's spend covers; zero means 30.
	HistoryDays int
	Alerts      domain.AlertConfig
	// Location is the time zone whose calendar days usage is totaled by. Nil
	// means the local time zone.
	Location *time.Location
	// Ticker schedules the tracker's deferred work. Nil means wall-clock
	// timers.
	Ticker Ticker
	// Log receives the tracker's warnings. Nil discards them.
	Log *slog.Logger
}

// Restored is the state a store kept from an earlier run. A session needs its
// StartedAt, StateAt and LastSeenAt, and a transition its At: Restore skips a
// session that lacks one and drops such a transition, so the view never shows
// a zero time. Restore works out LastActivityAt and Exited, which a store does
// not keep, from the rest.
type Restored struct {
	Accounts []domain.Account
	Sessions []domain.Session
	Samples  map[domain.ConfigDir]domain.WindowSamples
	Usage    []UsageRow
	// ValueBases are where the count behind each account's value per percent
	// had come to.
	ValueBases map[domain.ConfigDir]ValueBase
	Timelines  map[domain.SessionID][]domain.Transition
	// Processes are what the processes of the sessions last reported.
	Processes []ProcessReport
}

// KeyBy puts each session under the key of its path, and leaves out what r
// holds of an account under any other path. What was used there stays with the
// sessions and counts for no account. key is asked once for each path, as it can
// take time, and for those of the accounts first, in their order.
func (r *Restored) KeyBy(key func(domain.ConfigDir) domain.ConfigDir) {
	keys := make(map[domain.ConfigDir]domain.ConfigDir)
	keyOf := func(dir domain.ConfigDir) domain.ConfigDir {
		if _, asked := keys[dir]; !asked {
			keys[dir] = key(dir)
		}
		return keys[dir]
	}
	r.Accounts = slices.DeleteFunc(r.Accounts, func(a domain.Account) bool { return keyOf(a.Dir) != a.Dir })
	for i := range r.Sessions {
		r.Sessions[i].Dir = keyOf(r.Sessions[i].Dir)
	}
	maps.DeleteFunc(r.Samples, func(dir domain.ConfigDir, _ domain.WindowSamples) bool { return keyOf(dir) != dir })
	maps.DeleteFunc(r.ValueBases, func(dir domain.ConfigDir, _ ValueBase) bool { return keyOf(dir) != dir })
}

// sessionEntry is a session and what the tracker keeps alongside it.
type sessionEntry struct {
	session domain.Session
	// firstSeen is when the tracker first learned of the session. Unlike
	// StartedAt, which a poll moves back to the start of the process, it
	// dates a session that /clear began inside a running process.
	firstSeen time.Time
	timeline  []domain.Transition
	// replaces and replacedBy link the sessions /clear splits one terminal's
	// conversation into.
	replaces, replacedBy domain.SessionID
	// responses dates the rate limits the session's status line reports.
	responses responseClock
	// assigned is the account the session's project folder belongs to.
	assigned assignment
}

// Tracker holds the live state. It is safe for concurrent use: one lock
// guards everything, and the Recorder and subscribers are reached without
// ever blocking under it.
type Tracker struct {
	clock  Clock
	cfg    Config
	rec    Recorder
	ticker Ticker
	log    *slog.Logger

	mu sync.Mutex
	// newest is the latest reading of the clock, which tells when the clock
	// has been set back.
	newest time.Time
	// restoredAt is when Restore took over what an earlier server kept, zero
	// before that.
	restoredAt time.Time
	sessions   map[domain.SessionID]*sessionEntry
	accounts   map[domain.ConfigDir]*accountEntry
	usage      usageBook
	pending    pendingRequests
	alerts     alertDates
	historyOff bool
	pub        publisher
	// lookups holds the key of each folder whose physical path is being
	// looked up.
	lookups map[string]bool
}

// New returns an empty tracker that reads the time from clock and reports
// each change to rec, which must not block (see Recorder). A nil rec keeps
// nothing.
func New(clock Clock, cfg Config, rec Recorder) *Tracker {
	if rec == nil {
		rec = NopRecorder{}
	}
	// Views read these under the tracker's own lock, so it shares neither the
	// map nor a slice in it with the caller.
	cfg.Accounts = maps.Clone(cfg.Accounts)
	for dir, account := range cfg.Accounts {
		account.Credits = slices.Clone(account.Credits)
		cfg.Accounts[dir] = account
	}
	if cfg.HistoryDays <= 0 || cfg.HistoryDays > keepDays {
		cfg.HistoryDays = keepDays
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	ticker := cfg.Ticker
	if ticker == nil {
		ticker = wallTicker{}
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Tracker{
		clock:    clock,
		cfg:      cfg,
		rec:      rec,
		ticker:   ticker,
		log:      log,
		sessions: make(map[domain.SessionID]*sessionEntry),
		accounts: make(map[domain.ConfigDir]*accountEntry),
		usage:    newUsageBook(cfg.Location),
		pending:  newPendingRequests(),
		alerts:   make(alertDates),
		pub:      publisher{subscribers: make(map[chan View]struct{})},
		lookups:  make(map[string]bool),
	}
}

// Apply folds one event into the state. A Status also carries its account's
// rate limits, which count unless they are older news (see
// accountEntry.observe).
func (t *Tracker) Apply(e domain.Event) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.now()
	t.apply(e)
	t.changed()
}

// ApplyPoll folds in one poll of dir, taken at at: each entry, and then an
// absence for each session of dir that the poll no longer lists. A poll
// taken before the clock was set back and applied after is dated now.
func (t *Tracker) ApplyPoll(dir domain.ConfigDir, at time.Time, polls []domain.Poll) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	at = notAhead(at, now)
	t.account(dir)
	listed := make(map[domain.SessionID]bool, len(polls))
	for _, p := range onePerSession(polls) {
		listed[p.Session] = true
		p.At = notAhead(p.At, now)
		t.apply(p)
	}
	t.miss(domain.Absent{At: at, Dir: dir}, listed)
	t.changed()
}

// GiveUp ends the sessions of dir that gave no sign for domain.UnheardAfter, as
// nobody can look at them. The next sign brings a session back.
func (t *Tracker) GiveUp(dir domain.ConfigDir) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.miss(domain.Absent{At: t.now(), Dir: dir, Unheard: true}, nil)
	t.changed()
}

// miss applies absence to each session that is not listed and should be.
func (t *Tracker) miss(absence domain.Absent, listed map[domain.SessionID]bool) {
	var missing []domain.SessionID
	for id, e := range t.sessions {
		if e.session.MissedBy(absence.Dir) && e.session.State != domain.StateEnded && !listed[id] {
			missing = append(missing, id)
		}
	}
	slices.Sort(missing)
	for _, id := range missing {
		absence.Session = id
		t.apply(absence)
	}
}

// onePerSession keeps one entry for each session. After an in-place resume,
// `claude agents --all` lists a background session both as the record of its
// earlier run and as its live process; the live entry wins.
func onePerSession(polls []domain.Poll) []domain.Poll {
	at := make(map[domain.SessionID]int, len(polls))
	kept := make([]domain.Poll, 0, len(polls))
	for _, p := range polls {
		i, seen := at[p.Session]
		if !seen {
			at[p.Session] = len(kept)
			kept = append(kept, p)
			continue
		}
		if kept[i].PID == 0 && p.PID > 0 {
			kept[i] = p
		}
	}
	return kept
}

// RecordAPI attributes a model call to its session's account. A call for a
// session not yet known waits up to ten minutes for it to appear, and shows
// nothing until then.
func (t *Tracker) RecordAPI(r domain.APIRequest) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	e, ok := t.sessions[r.Session]
	if !ok {
		t.pending.hold(r, now)
		return
	}
	t.attach(e, r)
	t.changed()
}

// SetAccount records who an account belongs to. Its rate limits are left as
// they are, since status lines report them, and so is its email when a has
// none. A probe that finds the account as it was changes only ProbedAt, and
// is neither recorded nor published.
func (t *Tracker) SetAccount(a domain.Account) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.now()
	entry, isNew := t.accountEntry(a.Dir)
	before := entry.account
	entry.account.Label, entry.account.Plan, entry.account.Org = a.Label, a.Plan, a.Org
	entry.account.Auth, entry.account.ProbedAt = a.Auth, a.ProbedAt
	if a.Email != "" {
		entry.account.Email = a.Email
	}
	after := entry.account
	if isNew || !sameIdentity(before, after) {
		t.rec.AccountChanged(after, nil)
	}
	if isNew || t.shownDifferently(before, after) {
		t.changed()
	}
}

// AddAccounts lists the account of each dir from now on, though nothing has
// been seen of it yet: an account the config names is shown before any
// poll, probe or event reaches it, and while its config dir is missing. An
// account already known stays as it is.
func (t *Tracker) AddAccounts(dirs []domain.ConfigDir) {
	t.mu.Lock()
	defer t.mu.Unlock()
	added := false
	for _, dir := range dirs {
		if entry, isNew := t.accountEntry(dir); isNew {
			t.rec.AccountChanged(entry.account, nil)
			added = true
		}
	}
	if added {
		t.changed()
	}
}

// MoveSessions puts each session of from's account under to's, which is the same
// one by another path. What they have used counts where it did.
func (t *Tracker) MoveSessions(from, to domain.ConfigDir) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.account(to)
	for _, e := range t.sessions {
		if e.session.Dir == from {
			e.session.Dir = to
			t.rec.SessionChanged(e.session)
		}
	}
	t.changed()
}

// sameIdentity reports whether a and b describe the same owner and sign-in,
// however far apart they were probed.
func sameIdentity(a, b domain.Account) bool {
	return a.Label == b.Label && a.Email == b.Email && a.Plan == b.Plan && a.Org == b.Org && a.Auth == b.Auth
}

// shownDifferently reports whether the view shows who owns a differently
// from b.
func (t *Tracker) shownDifferently(a, b domain.Account) bool {
	return t.label(a) != t.label(b) || a.Email != b.Email || t.plan(a) != t.plan(b) || a.Auth != b.Auth
}

// RecordTo reports each change from now on to rec, in place of the Recorder
// the tracker had. It is for a store that has to be read first: until the
// tracker holds what such a store kept, it takes every account and session it
// meets for new, and rec would keep that instead.
func (t *Tracker) RecordTo(rec Recorder) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rec = rec
}

// HistoryOff has the view say from now on that the history is off.
func (t *Tracker) HistoryOff() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.historyOff = true
	t.changed()
}

// Restore installs the state a store kept from an earlier run. It is meant
// for startup: an account or session the tracker already knows is newer than
// the store's copy and stays as it is, and usage is added to what the
// tracker holds. Nothing restored is reported to the Recorder, which kept it.
func (t *Tracker) Restore(s Restored) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	t.restoredAt = now
	for _, a := range s.Accounts {
		if _, known := t.accounts[a.Dir]; known {
			continue
		}
		t.accounts[a.Dir] = restoredAccount(a, now)
	}
	for dir, samples := range s.Samples {
		entry, _ := t.accountEntry(dir)
		entry.restore(samples)
	}
	for _, row := range s.Usage {
		t.usage.add(row.Dir, row.Session, row.Model, row.Minute, usageOfRow(row))
		if entry, ok := t.accounts[row.Dir]; ok {
			entry.credits.recordCall(domain.CreditCall{BeganAt: row.began(), CostUSD: row.CostUSD, NoSign: row.NoCreditSign})
		}
	}
	for dir, base := range s.ValueBases {
		entry, _ := t.accountEntry(dir)
		if !entry.value.hasBegun() {
			// A time in the future is from before the clock was set right, and
			// until it came, no call or reading would count.
			entry.value = base.dated(func(at time.Time) time.Time { return earlier(at, now) })
		}
	}

	processes := make(map[domain.SessionID][]ProcessReport)
	for _, r := range s.Processes {
		processes[r.Session] = append(processes[r.Session], r)
	}
	var restored []*sessionEntry
	for _, session := range s.Sessions {
		if _, known := t.sessions[session.ID]; known || !isDated(session) {
			continue
		}
		t.accountEntry(session.Dir)
		timeline := datedTimeline(s.Timelines[session.ID])
		e := &sessionEntry{
			session:   restoredSession(session, timeline).CountAsListed(now),
			firstSeen: session.StartedAt,
			timeline:  timeline,
		}
		t.sessions[session.ID] = e
		restored = append(restored, e)
		for _, r := range processes[session.ID] {
			r.RespondedAt = earlier(r.RespondedAt, now)
			e.responses.keep(r)
		}
		for _, r := range t.pending.take(session.ID, now.Add(-pendingFor)) {
			t.attach(e, r)
		}
	}
	// A store can keep thousands of sessions, and only those of one process are
	// linked, so each looks among those of its own alone.
	byProcess := make(map[process][]*sessionEntry)
	for _, e := range t.sessions {
		byProcess[processOf(e)] = append(byProcess[processOf(e)], e)
	}
	for _, e := range restored {
		link(e, slices.Values(byProcess[processOf(e)]))
	}
	// The store keeps many days, and the view shows the last one. Assigning a
	// session has its folder looked up, so only those shown have it done now;
	// a hidden one has it done by the event that shows it.
	t.expire(now)
	for _, e := range t.shownSessions(now) {
		t.assign(e)
	}
	t.changed()
}

// restoredSession returns s, as a store kept it with timeline, with what the
// store does not keep worked out.
//
// It was last active when its state last changed or, if later, at its last
// status line. The loss of a session is nothing it did, so for a lost one the
// state before that counts. Never was it active after it was last seen, though
// a clock set back can leave a time in timeline that says so.
//
// One that ended or was parked has exited. A background session that failed is
// only presumed to have: its process can live on, and the store does not say.
func restoredSession(s domain.Session, timeline []domain.Transition) domain.Session {
	s.LastActivityAt = s.StateAt
	if s.Lost {
		s.LastActivityAt = beforeLoss(s, timeline)
	}
	if s.LastStatusAt.After(s.LastActivityAt) {
		s.LastActivityAt = s.LastStatusAt
	}
	s.LastActivityAt = earlier(s.LastActivityAt, s.LastSeenAt)
	if s.State == domain.StateError && s.Kind == domain.KindBackground {
		return s.PresumeExited()
	}
	s.Exited = !isOpen(s)
	return s
}

// LeftOpen reports whether s, as a store kept it, was open when last seen, so that
// an event to come is to tell what became of it. A failed background session is
// not: that its process has gone is taken for granted, and never recorded.
func LeftOpen(s domain.Session) bool { return !restoredSession(s, nil).Exited }

// beforeLoss returns when lost, whose timeline ends with its loss, entered the
// state it was lost from, or when it started if timeline does not say.
func beforeLoss(lost domain.Session, timeline []domain.Transition) time.Time {
	for _, tr := range slices.Backward(timeline) {
		if tr.State != domain.StateEnded {
			return tr.At
		}
	}
	return lost.StartedAt
}

func isDated(s domain.Session) bool {
	return !s.StartedAt.IsZero() && !s.StateAt.IsZero() && !s.LastSeenAt.IsZero()
}

// datedTimeline returns the last MaxTimeline of the transitions that carry a
// time, in a new slice.
func datedTimeline(timeline []domain.Transition) []domain.Transition {
	dated := slices.DeleteFunc(slices.Clone(timeline), func(tr domain.Transition) bool { return tr.At.IsZero() })
	return dated[max(0, len(dated)-MaxTimeline):]
}

// KnownDirs returns the config dir of every account seen, in order.
func (t *Tracker) KnownDirs() []domain.ConfigDir {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Sorted(maps.Keys(t.accounts))
}

// HasLive reports whether any session keeps the server awake: one that is open,
// in a process as far as is known, and not aged out. An aged one can live on,
// but one that is dead would keep the server up for good, and the polls that a
// server makes without a live session are enough to tell. A blocked session can
// be without a process for days, and the hooks of the next one start the server
// again.
func (t *Tracker) HasLive() bool {
	return t.anyShown(func(s domain.Session, _ time.Time) bool { return runs(s) })
}

// HasOpenIn reports whether any session of dir's account is open, in a process
// or without one, and so would be missed by a poll that no longer lists it.
func (t *Tracker) HasOpenIn(dir domain.ConfigDir) bool {
	return t.anyShown(func(s domain.Session, _ time.Time) bool { return s.Dir == dir && isOpen(s) })
}

// Unheard reports whether GiveUp would end any session of dir.
func (t *Tracker) Unheard(dir domain.ConfigDir) bool {
	return t.anyShown(func(s domain.Session, now time.Time) bool {
		absence := domain.Absent{At: now, Dir: dir, Unheard: true}
		return endsProcess(absence, s, domain.Apply(s, absence))
	})
}

// HasLostIn reports whether any session of dir's account was lost and has not
// aged out.
func (t *Tracker) HasLostIn(dir domain.ConfigDir) bool {
	return t.anyShown(func(s domain.Session, _ time.Time) bool { return s.Dir == dir && s.Lost })
}

// anyShown reports whether match accepts any session that has not aged out.
func (t *Tracker) anyShown(match func(s domain.Session, now time.Time) bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	for _, e := range t.sessions {
		if match(e.session, now) && !isAgedOut(e.session, now) {
			return true
		}
	}
	return false
}

// isOpen reports whether s is neither parked nor ended.
func isOpen(s domain.Session) bool {
	return s.State != domain.StateParked && s.State != domain.StateEnded
}

// runs reports whether s is open in a process, as far as is known.
func runs(s domain.Session) bool { return isOpen(s) && !s.ListedWithoutProcess() }

// Snapshot returns the view as of now.
func (t *Tracker) Snapshot() View {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.buildView(t.now())
}

// apply folds one event into its session, creating the session when the
// event is the first sign of it. A status line's rate limits are judged once
// the session holds what came with the line, its waiting calls included.
func (t *Tracker) apply(e domain.Event) {
	id, dir, at, sighting := subjectOf(e)
	if sighting {
		t.account(dir)
	}
	entry := t.applyToSession(e, id, dir, at)
	if st, ok := e.(domain.Status); ok {
		t.observeStatus(st, entry)
	}
}

// applyToSession folds e into session id, of dir, as of at, creating it when
// e is the first sign of it, and returns the session's entry, or nil when e
// is of no session the tracker keeps.
func (t *Tracker) applyToSession(e domain.Event, id domain.SessionID, dir domain.ConfigDir, at time.Time) *sessionEntry {
	if id == "" {
		return nil
	}
	entry, known := t.sessions[id]
	if !known {
		if !opensSession(e) {
			return nil
		}
		entry = &sessionEntry{session: domain.NewSession(id, dir, at), firstSeen: at}
		t.sessions[id] = entry
	}
	t.holdWait(entry.session)
	before := entry.session
	after := domain.Apply(before, e)
	if isHidden(before, t.newest) && after.Exited && findsNoProcess(e) {
		// That its process has gone is no news of a session the view was done
		// with, and no proof: a poll can miss a session that lives, or list the
		// old record of one resumed in another account. So the session stays as
		// it was. Nor is it recorded: Claude Code goes on listing the record,
		// and a session seen again by every server would never leave the store.
		return entry
	}
	entry.session = after
	if beginsProcess(e, before, after) {
		entry.assigned = assignment{}
	}
	t.assign(entry)
	entered := domain.Transition{At: after.StateAt, State: after.State, Reason: cmp.Or(after.WaitReason, after.EndReason)}
	switch {
	case !known || after.State != before.State:
		entry.timeline = appendTransition(entry.timeline, entered)
	case before.Lost:
		// Its end can come in after the loss, which the history may have pruned.
		entry.timeline = append(entry.timeline[:max(0, len(entry.timeline)-1)], entered)
	}
	if !known || after.WithoutWait() != before.WithoutWait() {
		t.rec.SessionChanged(after)
	}
	if endsProcess(e, before, after) {
		entry.responses.ended()
	}
	if h, ok := e.(domain.Hook); ok && h.StartsProcess() {
		entry.responses.started(h.PID)
	}
	if !known {
		for _, r := range t.pending.take(id, t.now().Add(-pendingFor)) {
			t.attach(entry, r)
		}
	}
	link(entry, maps.Values(t.sessions))
	return entry
}

// subjectOf returns the session, account and time an event is about, and
// whether it is a sighting of the session rather than of its absence.
func subjectOf(e domain.Event) (id domain.SessionID, dir domain.ConfigDir, at time.Time, sighting bool) {
	switch e := e.(type) {
	case domain.Hook:
		return e.Session, e.Dir, e.At, true
	case domain.Poll:
		return e.Session, e.Dir, e.At, true
	case domain.Status:
		return e.Session, e.Dir, e.At, true
	case domain.Absent:
		return e.Session, e.Dir, e.At, false
	default:
		return "", "", time.Time{}, false
	}
}

// opensSession reports whether e makes a session known that was not. An absence
// never does, and neither does the record `claude agents --all` keeps of a
// finished background session that started over a day ago and has no process:
// still listed, it would come back every time the old one expired.
func opensSession(e domain.Event) bool {
	switch e := e.(type) {
	case domain.Hook, domain.Status:
		return true
	case domain.Poll:
		return !finishedLongAgo(e)
	default:
		return false
	}
}

func finishedLongAgo(p domain.Poll) bool {
	return p.Finished() && p.PID == 0 && !p.StartedAt.IsZero() && p.At.Sub(p.StartedAt) > finishedKeep
}

// findsNoProcess reports whether e is a poll that does not list a process of
// its session, or not the session at all.
func findsNoProcess(e domain.Event) bool {
	switch e := e.(type) {
	case domain.Poll:
		return e.PID == 0
	case domain.Absent:
		return true
	default:
		return false
	}
}

// endsProcess reports whether e, which made after of the session before, tells
// that the process that ran it has gone. The session has ended then, or runs on
// in another process, on another account.
func endsProcess(e domain.Event, before, after domain.Session) bool {
	h, _ := e.(domain.Hook)
	return after.State == domain.StateEnded && before.State != domain.StateEnded ||
		after.Dir != before.Dir && (h.Name == "SessionEnd" || findsNoProcess(e))
}

func appendTransition(timeline []domain.Transition, tr domain.Transition) []domain.Transition {
	if len(timeline) < MaxTimeline {
		return append(timeline, tr)
	}
	copy(timeline, timeline[1:])
	timeline[len(timeline)-1] = tr
	return timeline
}

// observeStatus applies what a status line reports of its account: the rate
// limits, as fresh as the newest response the line's process is known to
// have got on that account, and the spend limit. session is the line's
// session, nil when it has none, and then no response is known.
func (t *Tracker) observeStatus(st domain.Status, session *sessionEntry) {
	var freshAs freshness
	if session != nil {
		session.responses.line(st, t.restoredAt)
		freshAs = session.responses.freshAs(st.Dir, st.PID)
	}
	t.observeLimits(st.Dir, st.Limits, freshAs)
	if session != nil {
		// After the account: if only one of the two is kept, the process's next
		// line says something new, and not that its reading is the older.
		if report, news := session.responses.report(st); news {
			t.rec.ProcessReported(report)
		}
	}
	if entry := t.account(st.Dir); entry.observeSpend(st.SpendLimit, st.At) {
		t.rec.AccountChanged(entry.account, nil)
	}
}

// observeLimits applies a status line's rate limits, as fresh as freshAs, to
// the account it came from.
func (t *Tracker) observeLimits(dir domain.ConfigDir, l domain.Limits, freshAs freshness) {
	entry := t.account(dir)
	counted := entry.countReading(l, freshAs.from)
	moved, sampled := entry.observe(l, freshAs)
	switch {
	case moved:
		t.rec.AccountChanged(entry.account, counted)
	case counted != nil:
		t.rec.ValueBaseSet(dir, *counted)
	}
	if sampled.FiveHour != nil || sampled.SevenDay != nil {
		t.rec.LimitSampled(dir, sampled)
	}
}

// callAccount returns the account that r, a model call of a session on the
// account in dir, counts for. A call names neither its process nor its config
// folder, only the email of an account that is signed in, and can come once the
// session runs on another. So that email tells, if one account alone has it.
func (t *Tracker) callAccount(dir domain.ConfigDir, r domain.APIRequest) domain.ConfigDir {
	found, accounts := dir, 0
	for other, e := range t.accounts {
		if r.Email != "" && e.account.Email == r.Email {
			found, accounts = other, accounts+1
		}
	}
	if accounts != 1 {
		return dir
	}
	return found
}

// canOnlyBe reports whether email can be that of the account in dir alone: each
// other one is known to have another.
func (t *Tracker) canOnlyBe(dir domain.ConfigDir, email string) bool {
	for other, e := range t.accounts {
		if other != dir && (e.account.Email == "" || e.account.Email == email) {
			return false
		}
	}
	return true
}

// attach records a model call of session s against its account. A request
// carries the account's email, which stands in when the account probe has
// not supplied one and no other account can have that email.
func (t *Tracker) attach(s *sessionEntry, r domain.APIRequest) {
	// A call stamped before the clock was set back is taken to end at the step,
	// as a poll is dated there. Left as it is, it would date its session ahead
	// of every response after the step, and seem to begin after a limit that it
	// began before. It still counts as newer than the responses held from
	// before the step, which is accepted: its session's next reading is taken
	// once, until another session's next response, and a call made at the limit
	// in between may go uncounted on credits.
	ended := notAhead(r.At, t.newest)
	s.responses.call(ended, r.DurationMS)
	dir := t.callAccount(s.session.Dir, r)
	entry := t.account(dir)
	t.usage.add(dir, r.Session, r.Model, r.At, usageOf(r))
	began := domain.StartOf(ended, r.DurationMS)
	entry.credits.recordCall(domain.CreditCall{BeganAt: began, CostUSD: r.CostUSD, NoSign: !r.SignOfCredits()})
	t.rec.UsageRecorded(dir, r, entry.countCall(began, ended, r.CostUSD, t.newest))
	if entry.account.Email == "" && r.Email != "" && t.canOnlyBe(dir, r.Email) {
		entry.account.Email = r.Email
		t.rec.AccountChanged(entry.account, nil)
	}
}

// account returns dir's account, reporting it to the Recorder when it is new.
func (t *Tracker) account(dir domain.ConfigDir) *accountEntry {
	entry, isNew := t.accountEntry(dir)
	if isNew {
		t.rec.AccountChanged(entry.account, nil)
	}
	return entry
}

// accountEntry returns dir's account, creating it when it is new.
func (t *Tracker) accountEntry(dir domain.ConfigDir) (entry *accountEntry, isNew bool) {
	if entry, ok := t.accounts[dir]; ok {
		return entry, false
	}
	entry = &accountEntry{account: domain.Account{Dir: dir}}
	t.accounts[dir] = entry
	return entry, true
}

// process tells sessions that one process ran from those of others.
type process struct {
	dir domain.ConfigDir
	pid int
}

func processOf(e *sessionEntry) process { return process{e.session.Dir, e.session.PID} }

// link joins e to the session /clear ended to start it, or to the session it
// started by ending with /clear, whichever applies, of those among. Either side
// can be known first: a hook's event can wait in the spool while a later one
// arrives, and the process ID may come only with a later event.
func link(e *sessionEntry, among iter.Seq[*sessionEntry]) {
	if e.session.PID <= 0 {
		return
	}
	if before := nearest(among, func(c *sessionEntry) (time.Duration, bool) { return clearGap(c, e) }); before != nil {
		before.replacedBy, e.replaces = e.session.ID, before.session.ID
	}
	if next := nearest(among, func(c *sessionEntry) (time.Duration, bool) { return clearGap(e, c) }); next != nil {
		e.replacedBy, next.replaces = next.session.ID, e.session.ID
	}
}

// clearGap reports how far from the /clear that ended before the session next
// began, and whether next is what replaced it.
func clearGap(before, next *sessionEntry) (time.Duration, bool) {
	if before == next || before.replacedBy != "" || next.replaces != "" ||
		before.session.EndReason != endReasonClear || processOf(before) != processOf(next) {
		return 0, false
	}
	gap := next.firstSeen.Sub(before.session.EndedAt).Abs()
	return gap, gap <= clearLinkWindow
}

// nearest returns the session of those among for which gap holds with the
// smallest gap, the lower ID breaking a tie, or nil when there is none.
func nearest(among iter.Seq[*sessionEntry], gap func(*sessionEntry) (time.Duration, bool)) *sessionEntry {
	var best *sessionEntry
	var bestGap time.Duration
	for c := range among {
		g, ok := gap(c)
		if !ok {
			continue
		}
		if best == nil || g < bestGap || (g == bestGap && c.session.ID < best.session.ID) {
			best, bestGap = c, g
		}
	}
	return best
}

// expire forgets what has aged out by now: sessions finished for a day,
// usage older than the days of the history, spend older than the share
// window, calls that waited too long for their session, and samples and
// calls older than any projection reads, but for those a span on credits
// still needs.
func (t *Tracker) expire(now time.Time) {
	for id, e := range t.sessions {
		if isAgedOut(e.session, now) && !e.session.ExitPresumed() {
			delete(t.sessions, id)
		}
	}
	t.usage.prune(dayOf(now, t.cfg.Location)-civilDay(t.cfg.HistoryDays)+1, now.Add(-shareWindow))
	t.pending.prune(now.Add(-pendingFor))
	horizon, oldest := now.Add(-sampleHorizon), now.Add(-t.creditHistory())
	for _, a := range t.accounts {
		a.credits.prune(domain.OnCreditsSpans(a.samples, now), horizon, oldest)
		a.pruneSamples(horizon, oldest)
	}
}

// isAgedOut reports whether the view is done with s at now: it was parked, it
// ended, or it failed and its process has gone, and that was a day ago.
func isAgedOut(s domain.Session, now time.Time) bool {
	finished := !isOpen(s) || s.State == domain.StateError && s.Exited
	return finished && !s.StateAt.After(now.Add(-finishedKeep))
}

// isHidden reports whether s has aged out at now but is kept, out of the view,
// as its exit is only presumed. It may live on, and once forgotten it would be
// started anew by the next sign of life, over what the store kept.
func isHidden(s domain.Session, now time.Time) bool {
	return s.ExitPresumed() && isAgedOut(s, now)
}

// awaitingNeedsYouAlert reports whether a session waits on the user but has
// not yet waited long enough to alert of what it now waits on.
func (t *Tracker) awaitingNeedsYouAlert(now time.Time) bool {
	for _, e := range t.sessions {
		if e.session.State == domain.StateNeedsYou && now.Sub(e.session.WaitingSince()) < t.cfg.Alerts.NeedsYouAfter {
			return true
		}
	}
	return false
}
