package domain

import "time"

// HeartbeatGrace is how long a session may go without a status line, while
// missing from the poll, before it counts as ended.
const HeartbeatGrace = 30 * time.Second

// pollGrace is how old the newest poll of a session may be for the next one to
// be counted on. A live session is polled every few seconds.
const pollGrace = 30 * time.Second

// UnheardAfter is how long a session may go without a sign of it, while no list of
// its account can be had, before it counts as ended.
const UnheardAfter = 24 * time.Hour

// The reasons of a loss: a list lacked the session, or none was to be had for
// UnheardAfter.
const (
	endReasonLost    = "lost"
	endReasonUnheard = "no sign for 24 hours"
)

// NewSession returns a session first seen at at, in StateStarting.
func NewSession(id SessionID, dir ConfigDir, at time.Time) Session {
	return Session{
		ID: id, Dir: dir, State: StateStarting,
		StateAt: at, StartedAt: at, LastSeenAt: at, LastActivityAt: at,
	}
}

// Apply returns s updated by e. It is pure, and total: an event no rule
// covers, such as an unknown hook name, notification type or poll status,
// leaves the state alone. It still counts as a sighting and an observation,
// and what it shows of the session's account and process is still recorded.
// These rules hold for every event:
//
//   - A Hook, Poll or Status is a sighting: LastSeenAt moves forward to its
//     time, never back. An Absent is not, nor is the record that a session left
//     behind in another account, nor what comes from a process that doesn't
//     count: see below. LastActivityAt moves in the same way with every Hook and
//     Status, but with a Poll only when the poll changes the state: being listed
//     is nothing the session did.
//   - The newest observation wins. An event older than the session's last
//     state change, or than its newest observation (a poll, an absence or a
//     main-session hook, but not a tool that finishes while the session waits;
//     whether or not that changed anything), is stale: it changes neither the
//     state nor the account nor the process ID. A status line observes nothing
//     about the state, so its one state change, from starting to idle, is
//     judged against the last state change alone.
//   - On an ended session, an event at or before EndedAt changes nothing but
//     LastSeenAt and LastActivityAt, and so does any later hook except the
//     session's own SessionStart, which reopens it, unless the session was lost
//     for want of any list: see below. A subagent's start and stop are noted
//     besides, whenever they are from, for the session's next process.
//   - A poll reopens an ended session when it shows a live process other
//     than the one the session ended in (any process, if it ended lost). A
//     background session's own verdict applies after the end as well: it
//     parks a finished one, and one that is blocked or working goes on.
//   - An absence takes nothing from an end that comes in after it. A SessionEnd
//     that only absences are newer than counts as if they had not come: it ends
//     the session, or gives one that was lost its own end.
//   - A session lost for want of any list is back with its next hook or status
//     line, as one first seen then. One that a list lacked isn't: Claude Code
//     may never list it, and it would come and go with each of its hooks.
//   - A poll entry without a live process never moves the account. From another
//     account it is the record the session left behind there, and changes
//     nothing: that one can stay for good.
//   - One process of a session counts. It can run in several at once, on an
//     account each, when it is resumed on another while its first window stays
//     open. While the one that counts runs, no other changes anything but the
//     subagents, which are the session's. Another one counts instead once it
//     starts, or has a new prompt of the user or for the user. Where only lists
//     tell, the one that started last counts.
//   - A process that waits for the user counts before one that has nothing to do:
//     one that idles, starts or has failed. So what another one waits on is shown
//     then, and dates from when it began. Any other sign of a turn makes its
//     process count in that case too. Neither idle_prompt nor a status line ever
//     does: an idle process sends both by itself.
//   - When the process that counts has gone, by its end or by its account's list,
//     another one that was just listed takes over at once, and no list that still
//     has one that ended undoes it. The end of one that doesn't count ends nothing
//     but the subagents.
//   - What a session did in one process, its state and its wait, is never that of
//     the next one that counts on another account. And which observation is the
//     newest is told for each of them alone.
//   - A session has exited once it has ended, or once a poll lists it as a
//     finished background session without a process. It runs again when a
//     hook or a poll that is not stale names its process, or when it moves to
//     any state but ended: not every Claude Code names the process its hooks
//     come from. A session that such a hook brings back runs in a process that
//     is not known, so its PID is 0.
//   - An absence changes nothing on a session that has exited. Where that is
//     only presumed (see PresumeExited), an absence past HeartbeatGrace
//     confirms it.
//   - WaitTool, WaitTarget and WaitSince name the session's own newest prompt
//     for as long as nothing speaks against its being the one the user is
//     asked. Whatever does, an event that is otherwise stale included, clears
//     all three: naming nothing is always allowed, naming the wrong tool never
//     is.
//   - A session goes on waiting when a tool of its own finishes, until a poll
//     tells more: see Wait.
//   - An error lasts until a new turn: Stop, idle_prompt and an idle poll
//     leave it in place.
//   - A wait for Enter lasts until the session goes on or another process runs
//     it. No poll tells of that wait: an idle one leaves it in place. So no newer
//     poll makes the session's own hooks about it stale, but for one that changed
//     the state.
//   - Stop and idle_prompt end a turn, and a background session's work can go
//     on after it. One that works or waits does so until a poll tells more.
func Apply(s Session, e Event) Session {
	switch e := e.(type) {
	case Hook:
		return forgetProcess(s, applyHook(s, e), e).takenOver(e.At)
	case Poll:
		return applyPoll(s, e).takenOver(e.At)
	case Absent:
		return applyAbsent(s, e).takenOver(e.At)
	case Status:
		return applyStatus(s, e)
	default:
		return s
	}
}

type hookRule func(Session, Hook) Session

// hookRules gives each hook's effect on a live session. A hook with no rule
// leaves the state alone: the subagent hooks, which only count, and any hook
// added after this was written.
var hookRules = map[string]hookRule{
	"SessionStart":      onSessionStart,
	"UserPromptSubmit":  enter(StateWorking, ""),
	"PermissionRequest": onPermissionRequest,
	"Notification":      onNotification,
	"PreToolUse":        onPreToolUse,
	"PostToolUse":       onPostToolUse,
	"Stop":              onStop,
	"StopFailure":       enter(StateError, ""),
	"PreCompact":        enter(StateCompacting, ""),
	"PostCompact":       onPostCompact,
	"SessionEnd":        onSessionEnd,
}

func applyHook(s Session, h Hook) Session {
	if s.leavesAside(h) {
		return s.afterHookAside(h)
	}
	if s.runsBeside(h.Dir, h.PID) {
		s = s.handedOver(h.At)
	}
	if s.overtakenByAbsences(h) {
		s = s.unmissed(h.At)
	}
	s.LastSeenAt, s.LastActivityAt = latest(s.LastSeenAt, h.At), latest(s.LastActivityAt, h.At)
	s = s.heardAgain(h.At)
	if s.State == StateEnded {
		return reopenOnStart(s.countAfterEnd(h), h)
	}
	s = countSubagents(s, h)
	if h.asks() {
		s.Wait = s.asked(h.At, true)
	}
	if s.staleAt(h.At) {
		return applyOvertaken(s, h)
	}
	// Subagent hooks run in the session's own process, so they record it too.
	s = noteHook(s, h)
	if h.AgentID != "" {
		if h.asks() {
			s.Wait = s.besideSubagent(h.At)
		}
		// A subagent's events say nothing about the session's own state. Its
		// prompts still show as the session needing you: the poll sees the
		// process waiting.
		return s
	}
	if s.mayWaitBeside(h) {
		// It tells nothing of the state, so it is no observation of it, and a
		// poll from just before it still counts.
		s.Wait = s.afterTool(h)
		return s
	}
	s = s.observed(h.At)
	rule, ok := hookRules[h.Name]
	if !ok {
		return s
	}
	return rule(s, h)
}

// applyOvertaken applies a hook that came in after a newer observation. That
// one knows better where the session stands, but a hook newer than the prompt
// known can still tell that this prompt was answered, or be the next one.
func applyOvertaken(s Session, h Hook) Session {
	if rule, ok := hookRules[h.Name]; ok && s.entersOrLeavesWaitForEnter(h) {
		return rule(s, h)
	}
	if h.AgentID != "" && h.asks() {
		s.Wait = s.besideSubagent(h.At)
	}
	if s.WaitSince.IsZero() || !h.At.After(s.WaitSince) {
		return s
	}
	if h.StartsProcess() || s.runsElsewhere(h.PID) {
		return s.forgetWait()
	}
	if h.AgentID != "" {
		return s
	}
	if s.mayWaitBeside(h) {
		s.Wait = s.afterTool(h)
		return s
	}
	rule, ok := hookRules[h.Name]
	if !ok {
		return s
	}
	after := rule(s, h)
	if after.State != StateNeedsYou {
		// The newer observation found something open all the same.
		return s.forgetWait()
	}
	s.Wait = after.Wait
	return s
}

// overtakenByAbsences reports whether h ends s and is older than absences alone. An
// absence is the one observation that is no sighting.
func (s Session) overtakenByAbsences(h Hook) bool {
	return h.Name == "SessionEnd" && h.AgentID == "" && h.Dir == s.Dir && s.staleAt(h.At) && !h.At.Before(s.LastSeenAt)
}

// unmissed returns s without the absences since at.
func (s Session) unmissed(at time.Time) Session {
	if s.Lost {
		s = moveTo(s, StateStarting, "", at)
	}
	s.observedAt = at
	return s
}

// heardAgain returns s, if it was lost for want of a list and then gave a sign at
// at, as it was when it was first seen.
func (s Session) heardAgain(at time.Time) Session {
	if s.EndReason != endReasonUnheard || s.endedBy(at) || s.staleAt(at) {
		return s
	}
	return moveTo(s, StateStarting, "", at)
}

func reopenOnStart(s Session, h Hook) Session {
	if h.Name != "SessionStart" || h.AgentID != "" || s.endedBy(h.At) || s.staleAt(h.At) {
		return s
	}
	s = noteHook(s, h).observed(h.At)
	return moveTo(s, StateStarting, "", h.At)
}

// noteHook records the account and process a current hook comes from.
func noteHook(s Session, h Hook) Session {
	if h.StartsProcess() {
		// The process known until now is another one, even with the same ID.
		// Its ID stays all the same until the new one is named.
		s = s.forgetWait()
		s.startedUnnamed = true
	}
	s = s.movedTo(h.Dir)
	if h.PID > 0 {
		s = s.runIn(h.PID).settleExited(false)
	}
	s.claimedAt, s.listedWithoutProcess = latest(s.claimedAt, h.At), false
	return s
}

// forgetProcess returns after, what h made of before, without its process ID
// when h names no process and yet has an exited session run again: that ID is
// of the process that went.
func forgetProcess(before, after Session, h Hook) Session {
	if h.PID <= 0 && before.Exited && !after.Exited {
		after.PID = 0
	}
	return after
}

func enter(state State, reason string) hookRule {
	return func(s Session, h Hook) Session { return moveTo(s, state, reason, h.At) }
}

// onSessionStart leaves the state to what comes next, as Claude Code fires the
// hook in the middle of a session's life too. But it ends a wait for Enter, with
// the process that waited: no poll would tell.
func onSessionStart(s Session, h Hook) Session {
	if s.waitsForEnter() {
		return moveTo(s, StateStarting, "", h.At)
	}
	return s
}

func onPermissionRequest(s Session, h Hook) Session {
	if h.isQuestion() {
		return askUser(s, reasonInput, h)
	}
	return askUser(s, reasonPermission, h)
}

// askUser has the session wait for reason on what h, a prompt of its own, asks
// the user about. Unlike StateAt, WaitSince moves with every new prompt.
func askUser(s Session, reason string, h Hook) Session {
	s = moveTo(s, StateNeedsYou, reason, h.At)
	s.Wait = s.naming(h)
	return s
}

func onNotification(s Session, h Hook) Session {
	switch h.NotificationType {
	case NotificationPermissionPrompt:
		if s.State == StateNeedsYou && s.told {
			// It comes a while after the prompt, for a question as well.
			return s
		}
		return notified(s, reasonPermission, h.At)
	case NotificationElicitationDialog, NotificationElicitationURLDialog, NotificationAgentNeedsInput:
		return notified(s, reasonInput, h.At)
	case NotificationIdlePrompt:
		return endTurn(s, h.At)
	case NotificationQuotaAutoResumeStale:
		return moveTo(s, StateNeedsYou, reasonLimitReset, h.At)
	default:
		return s
	}
}

// notified has the session wait for reason, as a notification at at says. A
// prompt has its notification some seconds after it, so one that comes long after
// the date kept for a subagent's prompt tells of another.
func notified(s Session, reason string, at time.Time) Session {
	if s.State != StateNeedsYou && at.Sub(s.askedAt) > pollGrace {
		s.Wait = s.asked(at, false)
	}
	return moveTo(s, StateNeedsYou, reason, at)
}

func onPreToolUse(s Session, h Hook) Session {
	if !h.isQuestion() {
		return s
	}
	return askUser(s, reasonInput, h)
}

// mayWaitBeside reports whether s may go on waiting once h, a tool of its own,
// has finished. Only the next poll can tell, so there has to be one.
func (s Session) mayWaitBeside(h Hook) bool {
	if h.Name != "PostToolUse" || s.State != StateNeedsYou || s.waitsForEnter() || h.At.Sub(s.listedAt) > pollGrace {
		return false
	}
	return s.beside || !s.onQuestion() || !h.isQuestion()
}

func onPostToolUse(s Session, h Hook) Session {
	if s.State != StateNeedsYou {
		return s
	}
	return moveTo(s, StateWorking, "", h.At)
}

func onStop(s Session, h Hook) Session { return endTurn(s, h.At) }

func endTurn(s Session, at time.Time) Session {
	if s.Kind == KindBackground && (s.State == StateWorking || s.State == StateNeedsYou) {
		return s.forgetWait()
	}
	return moveTo(s, idleUnlessError(s.State), "", at)
}

func idleUnlessError(current State) State {
	if current == StateError {
		return StateError
	}
	return StateIdle
}

func onPostCompact(s Session, h Hook) Session {
	if s.State != StateCompacting {
		// A newer signal has already moved the session on.
		return s
	}
	if s.prev == StateNeedsYou {
		// It compacts between two steps, when no prompt of its own is open.
		return moveTo(s, StateWorking, "", h.At)
	}
	return moveTo(s, s.prev, "", h.At)
}

func onSessionEnd(s Session, h Hook) Session {
	s = moveTo(s, StateEnded, "", h.At)
	s.EndReason = h.Reason
	return s
}

func applyPoll(s Session, p Poll) Session {
	if p.Dir != s.Dir && (p.PID == 0 || s.runsBeside(p.Dir, p.PID) || p.PID == s.other.PID && p.PID != s.PID) {
		return s.noting(p)
	}
	s.LastSeenAt = latest(s.LastSeenAt, p.At)
	if s.endedBy(p.At) {
		return s
	}
	if !p.At.Before(s.WaitSince) && s.promptGone(p) {
		s = s.forgetWait()
	}
	if s.staleAt(p.At) {
		return s
	}
	return s.listed(p)
}

// listed returns s as p has it, which is as new as all that is known.
func (s Session) listed(p Poll) Session {
	s = s.observed(p.At)
	// Decide before filling: whether an ended session reopens depends on the
	// process ID known until now.
	state, reason, ok := pollState(s, p)
	s = fillFromPoll(s.movedTo(p.Dir), p)
	if ok {
		s.listedAt = p.At
		switch {
		case state != StateNeedsYou:
			s.Wait = s.over(p.At)
		case s.State == StateNeedsYou && p.PID > 0 && p.Status != "waiting" && s.WaitReason != reason:
			// Blocked with no prompt open: the one there was has been answered.
			s.Wait = s.asked(p.At, false)
		}
		if state != s.State {
			s.LastActivityAt = latest(s.LastActivityAt, p.At)
		}
		s = moveTo(s, state, reason, p.At)
	}
	return noteExit(s, p)
}

// promptGone reports whether p, no older than the prompt that s waits on, no
// longer found it: in p the session does or waits for something else, or the
// process that asked does not run it.
func (s Session) promptGone(p Poll) bool {
	if p.PID == 0 || s.runsElsewhere(p.PID) || p.StartedAt.After(s.WaitSince) {
		return true
	}
	state, reason, ok := reportedState(s.State, p)
	// A blocked session whose status isn't waiting has no prompt open.
	return ok && (state != StateNeedsYou || p.Status != "waiting" || !s.canBeFor(reason))
}

// noteExit records whether the poll found the session's process gone. An
// ended session stays exited whatever the poll lists: that can be the process
// it ended in, on its way out. A background session that goes on without its
// process gets another, which is not known yet.
func noteExit(s Session, p Poll) Session {
	if s.State == StateEnded {
		return s
	}
	if p.PID > 0 {
		return s.settleExited(false).startProcess()
	}
	if _, _, settled := backgroundVerdict(p); settled {
		s = s.settleExited(p.Finished())
		if !s.Exited {
			s.PID = 0
		}
	}
	// An interactive session's entry may only leave its process out.
	s.listedWithoutProcess = p.Kind == KindBackground
	return s
}

// fillFromPoll copies what the poll knows about the session's process. A
// missing value never erases a known one.
func fillFromPoll(s Session, p Poll) Session {
	s.Kind = p.Kind
	if p.PID > 0 {
		s = s.runIn(p.PID)
		s.claimedAt = latest(s.claimedAt, p.StartedAt)
	}
	if p.Name != "" {
		s.Name = p.Name
	}
	if s.ProjectDir == "" {
		s.ProjectDir = p.Cwd
	}
	// The process may have started well before Loadline first saw it.
	if !p.StartedAt.IsZero() && p.StartedAt.Before(s.StartedAt) {
		s.StartedAt = p.StartedAt
	}
	return s
}

// pollState is the state a poll entry moves the session to. ok is false when
// the entry gives no reason to move it.
func pollState(s Session, p Poll) (state State, reason string, ok bool) {
	if s.State == StateEnded {
		return reopenState(s, p)
	}
	if s.waitsForEnter() && p.Kind == KindInteractive && p.Status == "idle" && !s.runsElsewhere(p.PID) {
		return s.State, s.WaitReason, true
	}
	return reportedState(s.State, p)
}

// reopenState is the state a poll entry brings an ended session back to.
// Without a process, only a background session's own verdict counts. A live
// process counts unless it is the one the session ended in: the poll that
// follows SessionEnd can still list the exiting process. A session that
// ended lost had no such exit, so any live process brings it back.
func reopenState(s Session, p Poll) (state State, reason string, ok bool) {
	if p.PID == 0 {
		return backgroundVerdict(p)
	}
	if !s.Lost && p.PID == s.PID {
		return s.State, "", false
	}
	if state, reason, ok = reportedState(s.State, p); !ok {
		// The process is alive but doing something this version can't name.
		state, reason = StateStarting, ""
	}
	return state, reason, true
}

// reportedState is the state a poll entry reports for a session currently in
// current. ok is false when the entry reports nothing this version
// understands.
func reportedState(current State, p Poll) (state State, reason string, ok bool) {
	if state, reason, ok = backgroundVerdict(p); ok {
		return state, reason, true
	}
	switch p.Status {
	case "busy":
		// Compaction runs as a busy turn; PostCompact is what ends it.
		if current == StateCompacting {
			return current, "", true
		}
		return StateWorking, "", true
	case "waiting":
		return StateNeedsYou, p.WaitingFor, true
	case "idle":
		if p.Kind == KindBackground && p.BgState == "working" && current != StateError {
			// Between two steps of its work.
			return StateWorking, "", true
		}
		return idleUnlessError(current), "", true
	default:
		return current, "", false
	}
}

// backgroundVerdict is the state a background session's own state settles,
// if it settles one. Blocked always means that the session needs the user,
// whatever its process does. For one that is done or working, the status of its
// process counts while that lives. Without one, it is parked, as it can be
// resumed, or between two steps of its work.
func backgroundVerdict(p Poll) (verdict State, reason string, ok bool) {
	if p.Kind != KindBackground {
		return verdict, "", false
	}
	switch p.BgState {
	case "failed":
		return StateError, "", true
	case "stopped":
		return StateEnded, "", true
	case "blocked":
		return StateNeedsYou, p.WaitingFor, true
	case "done":
		return StateParked, "", p.PID == 0
	case "working":
		return StateWorking, "", p.PID == 0
	default:
		return verdict, "", false
	}
}

func applyAbsent(s Session, a Absent) Session {
	// Only the poll of the session's own account can miss it. A session known
	// to have exited has nothing left to lose, even when its record goes.
	if a.Dir != s.Dir {
		return s.noneBeside(a.Dir)
	}
	if s.staleAt(a.At) || s.State == StateParked || s.Exited && !s.exitPresumed {
		return s
	}
	if a.Unheard && a.At.Sub(s.LastSeenAt) < UnheardAfter {
		return s
	}
	s = s.observed(a.At)
	// Until its first status line, a session is measured from its start, so
	// a new one gets the full grace.
	if a.At.Sub(latest(s.LastStatusAt, s.StartedAt)) <= HeartbeatGrace {
		return s
	}
	if s.exitPresumed {
		return s.settleExited(true)
	}
	s = moveTo(s, StateEnded, "", a.At)
	s.EndReason, s.Lost = endReasonLost, true
	// The process may live, and a list name it again.
	s.claimedAt = time.Time{}
	if a.Unheard {
		s.EndReason = endReasonUnheard
	}
	return s
}

func applyStatus(s Session, st Status) Session {
	if s.runsBeside(st.Dir, st.PID) {
		return s
	}
	s.LastSeenAt, s.LastActivityAt = latest(s.LastSeenAt, st.At), latest(s.LastActivityAt, st.At)
	if s.endedBy(st.At) {
		return s
	}
	s = s.heardAgain(st.At)
	if !s.staleAt(st.At) {
		s = s.movedTo(st.Dir)
	}
	// Judged against StateAt alone: see Apply.
	if s.State == StateStarting && !st.At.Before(s.StateAt) {
		s = moveTo(s, StateIdle, "", st.At)
	}
	// Each status line is a full snapshot, so only the newest counts. Its
	// rate limits belong to the account, which the tracker keeps.
	if st.At.Before(s.LastStatusAt) {
		return s
	}
	s.Metrics, s.LastStatusAt = st.Metrics, st.At
	if st.Name != "" {
		s.Name = st.Name
	}
	if st.ProjectDir != "" {
		s.ProjectDir = st.ProjectDir
	}
	return s
}

// moveTo puts the session in state, waiting for reason, as of at. A repeated
// signal never resets the time in state: StateAt and prev change only with the
// state. What the session waits on is forgotten on that change as well, and on
// a repeated signal only when that gives a reason the prompt known cannot have.
// StateNeedsYou, or another reason in it, is a new wait, unless a hook tells of
// those: then that hook dates it.
//
// The end is the one change of state that leaves the session without a process,
// and so without a subagent that runs: any other is taken to come from a live
// one, and a poll that knows better says so after.
func moveTo(s Session, state State, reason string, at time.Time) Session {
	before := s.WaitReason
	s.WaitReason = reason
	if state == s.State {
		if reason != "" && reason != before && !hookTells(reason) {
			s.Wait = s.asked(at, false)
		}
		if !s.canBeFor(reason) {
			return s.forgetWait()
		}
		return s
	}
	if s.State == StateEnded {
		s.EndedAt, s.EndReason, s.Lost = time.Time{}, "", false
	}
	if state == StateEnded {
		s = s.endProcess()
		s.EndedAt = at
	}
	switch {
	case state == StateEnded, state != StateNeedsYou && at.Sub(s.listedAt) > pollGrace:
		s.Wait = s.over(at)
	case state != StateNeedsYou:
		// Its own prompts are over, and only a poll tells of a subagent's.
		s.askedAt = s.subagentAskedAt
	case !hookTells(reason):
		s.Wait = s.asked(at, false)
	}
	s.prev, s.State, s.StateAt = s.State, state, at
	return s.forgetWait().settleExited(state == StateEnded)
}

// runIn returns s as run by the process pid. If that is another than the one
// known, what the session waited on went with the old one.
func (s Session) runIn(pid int) Session {
	if s.runsElsewhere(pid) {
		s = s.forgetWait()
	}
	s.PID, s.startedUnnamed = pid, false
	return s
}

// runsElsewhere reports whether pid names another process than the one that
// runs s. While that one has yet to be named, no ID can tell.
func (s Session) runsElsewhere(pid int) bool {
	return pid > 0 && s.PID > 0 && pid != s.PID && !s.startedUnnamed
}

// observed returns s with at as its newest observation. Before the first one, a
// session that a store kept may have asked something newer than what comes in
// now, up to when it was last seen.
func (s Session) observed(at time.Time) Session {
	if s.observedAt.IsZero() {
		s.unclearUntil = latest(s.unclearUntil, s.LastSeenAt)
	}
	s.observedAt = at
	return s
}

// forgetWait returns s naming no prompt that it waits on.
func (s Session) forgetWait() Session {
	s.Wait = s.unnamed()
	return s
}

// WithoutWait returns s without what it waits on, and without what was noted to
// tell that and which process counts. No history keeps these, but for the time of
// the newest wait.
func (s Session) WithoutWait() Session {
	s.Wait, s.startedUnnamed = Wait{}, false
	s.claimedAt, s.other = time.Time{}, otherProcess{}
	return s
}

// CountAsListed returns s as if a poll at at had said what it does: for one that a
// history kept, and that the first poll is yet to tell of. The process that the
// history names is taken to have counted until the session was last seen.
func (s Session) CountAsListed(at time.Time) Session {
	s.listedAt, s.claimedAt = at, s.LastSeenAt
	return s
}

// WaitingSince is when what a session in StateNeedsYou now waits on began, as
// far as is known. StateAt is when the session began to need its user, for
// that or for something before it, or when a poll came upon a subagent's prompt.
func (s Session) WaitingSince() time.Time {
	if s.askedAt.IsZero() {
		return s.StateAt
	}
	return s.askedAt
}

// settleExited returns s with its process known to have gone, or to live.
func (s Session) settleExited(exited bool) Session {
	s.Exited, s.exitPresumed, s.listedWithoutProcess = exited, false, false
	return s
}

// ListedWithoutProcess reports whether the newest poll listed s, a background
// session, without a process, and no hook has come since.
func (s Session) ListedWithoutProcess() bool { return s.listedWithoutProcess }

// PresumeExited returns s with its process taken to have gone, for a session
// whose process may live on for all that is known. The next event that tells
// settles it.
func (s Session) PresumeExited() Session {
	s.Exited, s.exitPresumed = true, true
	return s
}

// ExitPresumed reports whether Exited is only presumed. That is reason enough
// to hide what a dead process has no use for, but not to forget the session.
func (s Session) ExitPresumed() bool { return s.exitPresumed }

// Shifted returns s with every time it holds moved by d, those unset aside.
// It serves a clock that was set back: what was stamped before the step,
// moved back by as much, stays older than what is stamped after it.
func (s Session) Shifted(d time.Duration) Session {
	times := []*time.Time{
		&s.StateAt, &s.observedAt, &s.StartedAt, &s.LastSeenAt, &s.LastActivityAt, &s.LastStatusAt, &s.EndedAt,
		&s.WaitSince, &s.unclearUntil, &s.askedAt, &s.subagentAskedAt, &s.listedAt,
		&s.claimedAt, &s.other.At, &s.other.StartedAt, &s.other.askedAt,
	}
	for i := range maxTrackedSubagents {
		times = append(times, &s.running.seen[i].At, &s.stopped.seen[i].At, &s.carried.seen[i].At)
	}
	for _, t := range times {
		if !t.IsZero() {
			*t = t.Add(d)
		}
	}
	return s
}

// staleAt reports whether an event at t is older than what is already known
// of the session: its last state change or its newest observation.
func (s Session) staleAt(t time.Time) bool {
	return t.Before(s.StateAt) || t.Before(s.observedAt)
}

// endedBy reports whether the session had already ended at t.
func (s Session) endedBy(t time.Time) bool {
	return s.State == StateEnded && !t.After(s.EndedAt)
}

func latest(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
