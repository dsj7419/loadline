package tracker_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/tracker"
)

// moment is what happens in a session at sec: its hooks run, and from then on
// claude agents lists it as listed. Empty leaves the list as it was, and
// noAnswer has claude agents fail.
type moment struct {
	sec    int
	listed string
	hooks  []domain.Hook
}

const noAnswer = "no answer"

// heard is a needs-you alert as a page notifies of it: at sec, for a session
// that has waited since since.
type heard struct{ sec, since int }

// alertsHeard plays moments and returns the notifications of a page that is
// open throughout. As the server does, it lists the session every five seconds
// and soon after a hook. check, unless nil, sees the session each second.
func alertsHeard(t *testing.T, kind domain.Kind, until int, moments []moment, check func(sec int, s tracker.SessionView)) []heard {
	t.Helper()
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	var alerts []heard
	var known []int
	listed, kicked := "busy", false
	for sec := range until + 1 {
		h.clock.Set(at(sec))
		due := kicked || sec%5 == 0
		kicked = false
		for _, m := range moments {
			if m.sec != sec {
				continue
			}
			for _, e := range m.hooks {
				e.At, kicked = at(sec), true
				h.tr.Apply(e)
			}
			if m.listed != "" {
				listed = m.listed
			}
		}
		if due && listed != noAnswer {
			h.tr.ApplyPoll(dirA, at(sec), []domain.Poll{listedAs(sec, kind, listed)})
		}

		v := h.tr.Snapshot()
		for _, date := range needsYouSince(v) {
			if since := int(date.Sub(t0).Seconds()); !slices.Contains(known, since) {
				alerts, known = append(alerts, heard{sec, since}), append(known, since)
			}
		}
		if s, ok := findSession(v, s1); ok && check != nil {
			check(sec, s)
		}
	}
	return alerts
}

// listedAs is s1 in the words of claude agents: busy, idle, or waiting for what
// listed says. A background session that waits is blocked as well; "blocked"
// alone has no prompt open, and "gone" has no process either.
func listedAs(sec int, kind domain.Kind, listed string) domain.Poll {
	p := domain.Poll{At: at(sec), Dir: dirA, Session: s1, Kind: kind, PID: pidA, StartedAt: at(-60)}
	switch listed {
	case "busy", "idle":
		p.Status, p.BgState = listed, "working"
	case "blocked":
		p.Status, p.BgState = "idle", "blocked"
	case "gone":
		p.PID, p.BgState = 0, "blocked"
	default:
		p.Status, p.BgState, p.WaitingFor = "waiting", "blocked", listed
	}
	return p
}

func asks(tool string) domain.Hook {
	h := hook(0, s1, "PermissionRequest")
	h.ToolName = tool
	return h
}

func question() domain.Hook {
	h := hook(0, s1, "PreToolUse")
	h.ToolName = "AskUserQuestion"
	return h
}

func finishes(tool string) domain.Hook {
	h := hook(0, s1, "PostToolUse")
	h.ToolName = tool
	return h
}

func bySubagent(id string, h domain.Hook) domain.Hook {
	h.AgentID = id
	return h
}

func notifies(kind string) domain.Hook {
	h := hook(0, s1, "Notification")
	h.NotificationType = kind
	return h
}

func hooks(h ...domain.Hook) []domain.Hook { return h }

// besideTools adds a tool of the session's own that finishes every sec seconds,
// for two minutes.
func besideTools(sec int, moments ...moment) []moment {
	for at := moments[0].sec + sec; at <= 120; at += sec {
		moments = append(moments, moment{at, "", hooks(finishes("Read"))})
	}
	return moments
}

// questionAsked is what Claude Code runs for a question: it is a tool that asks
// for permission as well.
func questionAsked() []domain.Hook { return hooks(question(), asks("AskUserQuestion")) }

// hooks.md, "PermissionRequest input": a prompt has no tool_use_id, so a
// finished tool can't be matched to one. "PermissionDenied": the hook does not
// run when the user denies a prompt.
func TestAlerts_EachPromptIsHeardOnce(t *testing.T) {
	const permission, network, input = "permission prompt", "sandbox request", "input needed"
	for name, tc := range map[string]struct {
		kind    domain.Kind
		moments []moment
		want    []heard
	}{
		"other tools finish beside it": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))},
				{11, "", hooks(finishes("WebFetch"))},
				{16, "", hooks(notifies("permission_prompt"))},
				{28, "", hooks(finishes("Bash"))},
				{42, "", hooks(finishes("Read"), finishes("Bash"))},
			},
			want: []heard{{30, 10}},
		},
		"other tools finish beside a question": {
			moments: []moment{
				{10, input, hooks(question())}, {12, "", hooks(finishes("Read"))}, {41, "", hooks(finishes("Bash"))},
			},
			want: []heard{{30, 10}},
		},
		"a tool of its own finishes beside a subagent's": {
			moments: []moment{
				{10, permission, hooks(bySubagent("agent-1", asks("Bash")))}, {42, "", hooks(finishes("Read"))},
			},
			want: []heard{{30, 10}},
		},
		"the next comes after its answer": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))},
				{40, "busy", nil},
				{47, "", hooks(finishes("Bash"))},
				{52, permission, hooks(asks("Bash"))},
			},
			want: []heard{{30, 10}, {72, 52}},
		},
		"the next comes right after its answer": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))},
				{41, "busy", hooks(finishes("Bash"))},
				{42, permission, hooks(asks("Bash"))},
			},
			want: []heard{{30, 10}, {62, 42}},
		},
		"the next comes after a denial that no list showed": {
			moments: []moment{{10, permission, hooks(asks("Bash"))}, {43, "", hooks(asks("Bash"))}},
			want:    []heard{{30, 10}, {63, 43}},
		},
		"the next comes after a denial, and a tool finishes between": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))},
				{42, "", hooks(finishes("Read"))},
				{43, "", hooks(asks("Edit"))},
				{44, "", hooks(finishes("Read"))},
			},
			want: []heard{{30, 10}, {63, 43}},
		},
		"a subagent asks while it is open": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))},
				{40, "", hooks(bySubagent("agent-1", asks("Edit")))},
				{50, "", hooks(finishes("Bash"))},
				{70, "", hooks(finishes("Read"))},
			},
			want: []heard{{30, 10}, {60, 40}},
		},
		"subagents ask one after the other, and the last is answered first": {
			moments: []moment{
				{10, permission, hooks(bySubagent("agent-1", asks("Bash")))},
				{40, "", hooks(bySubagent("agent-2", asks("Bash")))},
				{70, "", hooks(bySubagent("agent-3", asks("Bash")))},
				{95, "", hooks(bySubagent("agent-3", finishes("Bash")))},
				{105, "", hooks(bySubagent("agent-1", finishes("Bash")))},
			},
			want: []heard{{30, 10}, {60, 40}, {90, 70}},
		},
		"subagents ask faster than an alert comes": {
			moments: []moment{
				{10, permission, hooks(bySubagent("agent-1", asks("Bash")))},
				{25, "", hooks(bySubagent("agent-2", asks("Bash")))},
				{40, "", hooks(bySubagent("agent-3", asks("Bash")))},
			},
			want: []heard{{30, 25}, {60, 40}},
		},
		// hooks.md, "PermissionRequest": no such hook runs for a sandboxed
		// command's network request.
		"the command allowed asks for the network at once": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))}, {41, network, nil}, {47, "", hooks(notifies("permission_prompt"))},
			},
			want: []heard{{30, 10}, {68, 48}},
		},
		"the command asks for the network a second time at once": {
			moments: []moment{
				{10, network, nil}, {16, "", hooks(notifies("permission_prompt"))}, {47, "", hooks(notifies("permission_prompt"))},
			},
			want: []heard{{30, 17}, {68, 48}},
		},
		"a session waits for Enter after its usage limit has reset": {
			moments: []moment{
				{10, "idle", hooks(hook(0, s1, "StopFailure"))},
				{40, "", hooks(notifies("quota_auto_resume_stale"))},
				{90, "busy", hooks(hook(0, s1, "UserPromptSubmit"))},
				{100, "idle", hooks(hook(0, s1, "Stop"))},
			},
			want: []heard{{60, 40}},
		},
		"a server asks for input at once": {
			moments: []moment{
				{10, permission, hooks(asks("mcp__notes__add"))}, {41, input, nil}, {47, "", hooks(notifies("elicitation_dialog"))},
			},
			want: []heard{{30, 10}, {67, 47}},
		},
		"a server asks for input as claude agents fails": {
			moments: []moment{
				{10, permission, hooks(asks("mcp__notes__add"))},
				{41, noAnswer, nil},
				{47, "", hooks(notifies("elicitation_dialog"))},
			},
			want: []heard{{30, 10}, {67, 47}},
		},
		"a server asks for input as a question is answered": {
			moments: []moment{{10, input, hooks(question())}, {41, "", hooks(finishes("AskUserQuestion"))}},
			want:    []heard{{30, 10}, {62, 42}},
		},
		"the session is blocked without a prompt after it": {
			kind:    domain.KindBackground,
			moments: []moment{{10, permission, hooks(asks("Bash"))}, {41, "blocked", nil}},
			want:    []heard{{30, 10}, {65, 45}},
		},
		"its process goes, and the session stays blocked": {
			kind:    domain.KindBackground,
			moments: []moment{{10, permission, hooks(asks("Bash"))}, {41, "gone", nil}},
			want:    []heard{{30, 10}},
		},
		// Nothing tells the network request that waits from another that came
		// when the user had answered it.
		"a tool finishes beside a request that no hook tells of": {
			moments: []moment{{10, network, nil}, {40, "", hooks(finishes("Read"))}},
			want:    []heard{{30, 10}, {60, 40}},
		},
		// sub-agents.md, "Run subagents in foreground or background": a background
		// subagent asks in the main conversation, which goes on meanwhile.
		"tools go on finishing beside a request that no hook tells of": {
			moments: besideTools(6, moment{10, network, nil}, moment{16, "", hooks(notifies("permission_prompt"))}),
			want:    []heard{{30, 28}},
		},
		"tools go on finishing beside a form": {
			moments: besideTools(12, moment{10, input, nil}, moment{16, "", hooks(notifies("elicitation_dialog"))}),
			want:    []heard{{30, 16}},
		},
		"tools finish beside a question and a subagent's prompt": {
			moments: besideTools(12, moment{10, input, questionAsked()}, moment{14, "", hooks(bySubagent("agent-1", asks("Bash")))}),
			want:    []heard{{30, 14}},
		},
		"a subagent asks beside a request that no hook tells of": {
			moments: besideTools(12, moment{10, network, nil}, moment{53, "", hooks(bySubagent("agent-1", asks("Bash")))}),
			want:    []heard{{30, 22}, {73, 53}},
		},
		"a question has a notification of its own": {
			moments: []moment{
				{10, input, questionAsked()}, {45, "", hooks(notifies("permission_prompt"))}, {50, "", hooks(notifies("agent_needs_input"))},
			},
			want: []heard{{30, 10}},
		},
		"a question and a subagent's prompt have notifications": {
			moments: []moment{
				{10, input, questionAsked()}, {14, "", hooks(bySubagent("agent-1", asks("Bash")))}, {45, "", hooks(notifies("permission_prompt"))},
			},
			want: []heard{{30, 14}},
		},
		"the next question comes after one was turned down": {
			moments: []moment{{10, input, questionAsked()}, {43, "", questionAsked()}},
			want:    []heard{{30, 10}, {63, 43}},
		},
		"a server asks for input a second time at once": {
			moments: []moment{
				{10, input, nil}, {16, "", hooks(notifies("elicitation_dialog"))}, {47, "", hooks(notifies("elicitation_url_dialog"))},
			},
			want: []heard{{30, 16}, {67, 47}},
		},
		// Only the session's own prompts are over when it goes on.
		"the session compacts beside a subagent's prompt": {
			moments: []moment{
				{12, permission, hooks(bySubagent("agent-1", asks("Bash")))}, {40, "", hooks(hook(0, s1, "PreCompact"))}, {55, "", hooks(hook(0, s1, "PostCompact"))},
			},
			want: []heard{{32, 12}},
		},
		"the session compacts beside a subagent's prompt that has not been heard": {
			moments: []moment{
				{12, permission, hooks(bySubagent("agent-1", asks("Bash")))}, {22, "", hooks(hook(0, s1, "PreCompact"))}, {27, "", hooks(hook(0, s1, "PostCompact"))},
			},
			want: []heard{{32, 12}},
		},
		"the session's turns end and begin beside a subagent's prompt": {
			moments: []moment{
				{12, permission, hooks(bySubagent("agent-1", asks("Bash")))},
				{41, "", hooks(hook(0, s1, "Stop"))},
				{51, "", hooks(hook(0, s1, "UserPromptSubmit"))},
				{61, "", hooks(hook(0, s1, "StopFailure"))},
			},
			want: []heard{{32, 12}},
		},
		"the session compacts once its own prompt beside a subagent's was answered": {
			moments: []moment{
				{12, permission, hooks(bySubagent("agent-1", asks("Bash")))},
				{40, "", hooks(asks("Edit"))},
				{65, "", hooks(finishes("Edit"), hook(0, s1, "PreCompact"))},
			},
			want: []heard{{32, 12}, {60, 40}},
		},
		// No list tells whether the subagent's was answered.
		"a prompt comes long after a subagent's as claude agents fails": {
			moments: []moment{
				{12, permission, hooks(bySubagent("agent-1", asks("Bash")))},
				{41, noAnswer, hooks(asks("Edit"))},
				{75, "", hooks(finishes("Edit"))},
				{90, "", hooks(notifies("permission_prompt"))},
			},
			want: []heard{{32, 12}, {61, 41}, {110, 90}},
		},
		// It comes too late to be of the subagent's prompt, which was answered.
		"a notification comes long after a subagent's prompt as claude agents fails": {
			moments: []moment{
				{10, permission, hooks(bySubagent("agent-1", asks("Bash")))},
				{34, noAnswer, nil},
				{36, "", hooks(hook(0, s1, "UserPromptSubmit"))},
				{46, "", hooks(notifies("permission_prompt"))},
			},
			want: []heard{{30, 10}, {66, 46}},
		},
		"a session asks for input long after a subagent's prompt as claude agents fails": {
			moments: []moment{
				{10, permission, hooks(bySubagent("agent-1", asks("Bash")))},
				{34, noAnswer, nil},
				{36, "", hooks(hook(0, s1, "UserPromptSubmit"))},
				{46, "", hooks(notifies("agent_needs_input"))},
			},
			want: []heard{{30, 10}, {66, 46}},
		},
		"the session compacts, and a request that no hook tells of comes at once": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))}, {41, network, hooks(finishes("Bash"), hook(0, s1, "PreCompact"))},
			},
			want: []heard{{30, 10}, {62, 42}},
		},
		"a question is answered beside a prompt that has not been heard": {
			moments: []moment{
				{10, permission, hooks(asks("Bash"))}, {20, "", questionAsked()}, {25, "", hooks(finishes("AskUserQuestion"))},
			},
			want: []heard{{30, 20}},
		},
		// What the question's hook told of is over.
		"a tool finishes beside a request that came once a question was answered": {
			moments: []moment{
				{10, input, questionAsked()}, {40, network, hooks(finishes("AskUserQuestion"))}, {50, "", hooks(finishes("Read"))},
			},
			want: []heard{{30, 10}, {60, 50}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := alertsHeard(t, tc.kind, 130, tc.moments, nil); !slices.Equal(got, tc.want) {
				t.Errorf("heard, as {at, waiting since}: %v, want %v", got, tc.want)
			}
		})
	}
}

// The page shows one wait, without a moment of work in it, and what it is for.
func TestTracker_AToolThatFinishesBesideAPromptLeavesItAsItIs(t *testing.T) {
	asked := asks("Edit")
	asked.ToolTarget = "…/harbor-api/main.go"
	moments := []moment{
		{10, "permission prompt", hooks(asked)},
		{13, "", hooks(finishes("Edit"))},
		{31, "", hooks(finishes("Read"))},
		{50, "busy", nil},
	}
	alertsHeard(t, domain.KindInteractive, 60, moments, func(sec int, s tracker.SessionView) {
		got := fmt.Sprintf("%v %s %s", s.State, s.WaitTool, s.WaitTarget)
		switch {
		case sec >= 10 && sec < 50 && (got != "needs_you Edit …/harbor-api/main.go" || !s.StateAt.Equal(at(10)) || !time.Time(s.WaitSince).Equal(at(10))):
			t.Errorf("at %d s: %s, in its state since %s, asked at %s; want it as it was asked at %s", sec, got, s.StateAt, time.Time(s.WaitSince), at(10))
		case sec >= 50 && s.State != domain.StateWorking:
			t.Errorf("at %d s: %v, want working", sec, s.State)
		case sec == 60 && len(s.Timeline) != 3:
			t.Errorf("timeline %+v, want starting or working, needs you, working", s.Timeline)
		}
	})
}

// The page counts how long a session has waited from the time that its alert has.
func TestTracker_TheRowAndTheAlertCountFromTheSameTime(t *testing.T) {
	const permission = "permission prompt"
	for name, tc := range map[string]struct {
		moments []moment
		want    int
	}{
		"a tool finishes beside two prompts": {[]moment{
			{10, permission, hooks(asks("Bash"))}, {40, "", hooks(asks("Edit"))}, {65, "", hooks(finishes("Read"))},
		}, 40},
		"a subagent asks beside a prompt": {[]moment{
			{10, permission, hooks(asks("Bash"))}, {40, "", hooks(bySubagent("agent-1", asks("Edit")))},
		}, 40},
		"a request that no hook tells of": {[]moment{{10, "sandbox request", nil}}, 10},
	} {
		t.Run(name, func(t *testing.T) {
			var row time.Time
			got := alertsHeard(t, domain.KindInteractive, 90, tc.moments, func(_ int, s tracker.SessionView) { row = time.Time(s.WaitSince) })
			if alerted := got[len(got)-1].since; !row.Equal(at(tc.want)) || alerted != tc.want {
				t.Errorf("the row counts from %s and the alert from %d s, want both from %d s", row, alerted, tc.want)
			}
		})
	}
}

// While claude agents fails, only the hook can end the wait.
func TestTracker_AFinishedToolAnswersThePromptWhileNoListComes(t *testing.T) {
	moments := []moment{
		{5, noAnswer, nil}, {60, "", hooks(asks("Bash"))}, {65, "", hooks(finishes("Bash"))},
	}
	if got := alertsHeard(t, domain.KindInteractive, 120, moments, nil); len(got) != 0 {
		t.Errorf("heard %v, want nothing of a prompt answered after 5 s", got)
	}
}

// A hook is a process of its own, and one that starts slowly comes in after a
// list that was asked for later.
func TestTracker_APromptThatComesInAfterANewerListAlerts(t *testing.T) {
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	list := func(sec int) {
		h.clock.Set(at(sec))
		h.tr.ApplyPoll(dirA, at(sec), []domain.Poll{listedAs(sec, domain.KindInteractive, "permission prompt")})
	}
	first, next := asks("Bash"), asks("Edit")
	first.At, next.At = at(10), at(44)
	list(5)
	h.clock.Set(at(10))
	h.tr.Apply(first)
	list(40)
	if got := needsYouSince(h.tr.Snapshot()); len(got) != 1 {
		t.Fatalf("alerts since %v, want one", got)
	}
	list(45)
	h.tr.Apply(next)
	list(70)

	if got := needsYouSince(h.tr.Snapshot()); len(got) != 1 || !got[0].Equal(at(44)) {
		t.Errorf("alerts since %v, want one since %s", got, at(44))
	}
}

// No event comes at the moment a wait has lasted long enough.
func TestTracker_TheNextPromptOfAWaitThatHasAlertedAlertsOnTime(t *testing.T) {
	h := newHarness(t, tracker.Config{Alerts: defaultAlerts})
	views, cancel := h.subscribe()
	defer cancel()
	h.tr.Apply(hook(0, s1, "PermissionRequest"))
	receive(t, views)
	h.clock.Set(at(20))
	h.ticker.fire()
	if got := needsYouSince(receive(t, views)); !slices.Equal(got, []time.Time{at(0)}) {
		t.Fatalf("alerts since %v, want the one since %s", got, at(0))
	}
	h.clock.Set(at(30))
	h.tr.Apply(hook(30, s1, "PermissionRequest"))
	receive(t, views)

	h.clock.Set(at(50))
	h.ticker.fire()

	if got := needsYouSince(receive(t, views)); !slices.Equal(got, []time.Time{at(30)}) {
		t.Errorf("alerts since %v, want the one since %s", got, at(30))
	}
}
