package domain_test

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

func subagentHook(sec int, name, agent string) domain.Hook {
	h := hook(sec, name)
	h.AgentID = agent
	return h
}

func applyAll(s domain.Session, events ...domain.Event) domain.Session {
	for _, e := range events {
		s = domain.Apply(s, e)
	}
	return s
}

func working() domain.Session { return applyAll(fresh(), hook(1, "UserPromptSubmit")) }

// A start can come in after its stop: it was spooled, because the server did
// not answer within the hook's 300 ms, and the drain delivers it up to ten
// seconds later.
func TestApply_SubagentCountDoesNotDependOnArrivalOrder(t *testing.T) {
	inOrder := applyAll(working(),
		subagentHook(10, "SubagentStart", "agent-1"),
		subagentHook(20, "SubagentStop", "agent-1"),
	)
	outOfOrder := applyAll(working(),
		subagentHook(20, "SubagentStop", "agent-1"),
		subagentHook(10, "SubagentStart", "agent-1"),
	)

	if inOrder.Subagents != 0 || outOfOrder.Subagents != 0 {
		t.Errorf("start then stop leaves %d subagents, stop then start %d; want 0 both ways", inOrder.Subagents, outOfOrder.Subagents)
	}
}

func TestApply_SubagentStopBeforeItsStartCancelsOnlyThatStart(t *testing.T) {
	got := applyAll(working(),
		subagentHook(20, "SubagentStop", "agent-1"),
		subagentHook(10, "SubagentStart", "agent-1"),
		subagentHook(30, "SubagentStart", "agent-2"),
	)

	if got.Subagents != 1 {
		t.Errorf("Subagents = %d, want 1: agent-2 is running", got.Subagents)
	}
}

func TestApply_SubagentStartedTwiceCountsOnce(t *testing.T) {
	got := applyAll(working(),
		subagentHook(10, "SubagentStart", "agent-1"),
		subagentHook(11, "SubagentStart", "agent-1"),
	)
	if got.Subagents != 1 {
		t.Fatalf("Subagents = %d, want 1", got.Subagents)
	}

	got = domain.Apply(got, subagentHook(20, "SubagentStop", "agent-1"))
	if got.Subagents != 0 {
		t.Errorf("Subagents = %d after its stop, want 0", got.Subagents)
	}
}

func TestApply_SubagentsAreCountedUpTo32(t *testing.T) {
	s := working()
	for i := range 33 {
		s = domain.Apply(s, subagentHook(10, "SubagentStart", fmt.Sprintf("agent-%d", i)))
	}
	if s.Subagents != 32 {
		t.Fatalf("33 started: Subagents = %d, want 32", s.Subagents)
	}

	s = domain.Apply(s, subagentHook(20, "SubagentStop", "agent-0"))
	s = domain.Apply(s, subagentHook(20, "SubagentStop", "agent-32"))
	if s.Subagents != 31 {
		t.Errorf("after the stops of a counted subagent and the uncounted one: Subagents = %d, want 31", s.Subagents)
	}
}

func TestApply_UnmatchedStopsAreRememberedUpTo32(t *testing.T) {
	s := working()
	for i := range 33 {
		s = domain.Apply(s, subagentHook(20, "SubagentStop", fmt.Sprintf("agent-%d", i)))
	}

	s = domain.Apply(s, subagentHook(10, "SubagentStart", "agent-32"))
	if s.Subagents != 0 {
		t.Fatalf("the late start of a remembered stop: Subagents = %d, want 0", s.Subagents)
	}
	s = domain.Apply(s, subagentHook(10, "SubagentStart", "agent-0"))
	if s.Subagents != 1 {
		t.Errorf("the late start of a forgotten stop: Subagents = %d, want 1", s.Subagents)
	}
}

func TestApply_EndingForgetsTheSubagents(t *testing.T) {
	s := applyAll(working(), subagentHook(10, "SubagentStart", "agent-1"), sessionEnd(20, "other"))
	s = applyAll(s, sessionStart(30, "resume"), subagentHook(40, "SubagentStop", "agent-1"), subagentHook(41, "SubagentStart", "agent-2"))

	if s.Subagents != 1 {
		t.Errorf("Subagents = %d, want 1: agent-2 is running in the reopened session", s.Subagents)
	}
}

// agent-view.md, "The supervisor process": "When a session's process stops or
// restarts, the background shell commands and background subagents Claude started
// in it carry over to its next process." A session moved to the background from a
// terminal takes them along as well.
func TestApply_SubagentsCarryOverToABackgroundSessionsNextProcess(t *testing.T) {
	twoRun := []domain.Event{subagentHook(10, "SubagentStart", "agent-1"), subagentHook(11, "SubagentStart", "agent-2")}
	inTerminal := applyAll(working(), twoRun...)
	inBackground := applyAll(applyAll(working(), liveBackground(5, "working", "busy")), twoRun...)
	end, resume := sessionEnd(20, "other"), hookFrom(newPID, sessionStart(21, "resume"))
	listed := func(sec int) domain.Event { return pollFrom(newPID, liveBackground(sec, "working", "busy")) }
	next := func(sec int, name, agent string) domain.Event {
		return hookFrom(newPID, subagentHook(sec, name, agent))
	}
	for name, tc := range map[string]struct {
		start  domain.Session
		events []domain.Event
		want   int
	}{
		"its process restarted":                          {inBackground, []domain.Event{end, resume, listed(22)}, 2},
		"known from the list alone":                      {inBackground, []domain.Event{end, listed(22)}, 2},
		"stopped, and started again":                     {inBackground, []domain.Event{background(20, "stopped"), resume, listed(22)}, 2},
		"moved there from a terminal":                    {inTerminal, []domain.Event{end, resume, listed(22)}, 2},
		"moved there, its old process the last to end":   {inTerminal, []domain.Event{hookFrom(newPID, sessionStart(19, "resume")), end, listed(22)}, 2},
		"moved there, its old process listed once more":  {inTerminal, []domain.Event{end, poll(21, "idle"), hookFrom(newPID, sessionStart(22, "resume")), listed(23)}, 2},
		"restarted twice between two lists":              {inBackground, []domain.Event{end, resume, hookFrom(newPID, sessionEnd(22, "other")), hookFrom(newPID+1, sessionStart(23, "resume")), pollFrom(newPID+1, liveBackground(24, "working", "busy"))}, 2},
		"while it has no process":                        {inBackground, []domain.Event{end}, 0},
		"going on, its next process still to come":       {inBackground, []domain.Event{end, background(21, "working")}, 0},
		"resumed in a terminal":                          {inTerminal, []domain.Event{end, resume, pollFrom(newPID, poll(22, "busy"))}, 0},
		"resumed in a terminal, its old one ends last":   {inTerminal, []domain.Event{hookFrom(newPID, sessionStart(19, "resume")), end, pollFrom(newPID, poll(22, "busy"))}, 0},
		"resumed in a terminal, and moved from there":    {inTerminal, []domain.Event{end, resume, pollFrom(newPID, poll(22, "busy")), listed(30)}, 0},
		"one started again there, before the list":       {inBackground, []domain.Event{end, resume, next(22, "SubagentStart", "agent-1"), listed(23)}, 2},
		"one started again there, after the list":        {inBackground, []domain.Event{end, resume, listed(22), next(23, "SubagentStart", "agent-1")}, 2},
		"one stopped there, before the list":             {inBackground, []domain.Event{end, resume, next(22, "SubagentStop", "agent-1"), listed(23)}, 1},
		"one stopped there, after the list":              {inBackground, []domain.Event{end, resume, listed(22), next(23, "SubagentStop", "agent-1")}, 1},
		"one stopped before the end, and that came late": {inBackground, []domain.Event{end, subagentHook(19, "SubagentStop", "agent-1"), resume, listed(22)}, 1},
		"given up, and back with a tool":                 {inBackground, []domain.Event{unheard(90000), hook(90010, "PostToolUse"), liveBackground(90011, "working", "busy")}, 2},
		"one stopped between two restarts":               {inBackground, []domain.Event{end, resume, next(22, "SubagentStop", "agent-1"), hookFrom(newPID, sessionEnd(23, "other")), pollFrom(newPID+1, liveBackground(24, "working", "busy"))}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			if got := applyAll(tc.start, tc.events...); got.Subagents != tc.want {
				t.Errorf("Subagents = %d, want %d", got.Subagents, tc.want)
			}
		})
	}
}

// A hook that the server was too slow for is spooled, so any can come in after
// any other, and after a list.
func TestApply_CarriedSubagentsCountTheSameInAnyOrder(t *testing.T) {
	inBackground := applyAll(working(), liveBackground(5, "working", "busy"))
	end, resume := sessionEnd(20, "other"), hookFrom(newPID, sessionStart(21, "resume"))
	listed := pollFrom(newPID, liveBackground(25, "working", "busy"))
	for name, tc := range map[string]struct {
		events []domain.Event
		want   int
	}{
		"one of two stopped before the end": {[]domain.Event{
			subagentHook(10, "SubagentStart", "agent-1"), subagentHook(11, "SubagentStart", "agent-2"), subagentHook(12, "SubagentStop", "agent-2"),
			end, resume, listed,
		}, 1},
		"stopped and started again before the end": {[]domain.Event{
			subagentHook(10, "SubagentStart", "agent-1"), subagentHook(12, "SubagentStop", "agent-1"), subagentHook(15, "SubagentStart", "agent-1"),
			end, resume, listed,
		}, 1},
		"one stopped and one started in the next process": {[]domain.Event{
			subagentHook(10, "SubagentStart", "agent-1"), end, resume,
			hookFrom(newPID, subagentHook(22, "SubagentStart", "agent-2")), hookFrom(newPID, subagentHook(23, "SubagentStop", "agent-1")), listed,
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			for _, order := range ordersOf(tc.events) {
				if got := applyAll(inBackground, order...); got.Subagents != tc.want {
					t.Fatalf("Subagents = %d, want %d, after %+v", got.Subagents, tc.want, order)
				}
			}
		})
	}
}

func ordersOf(events []domain.Event) [][]domain.Event {
	if len(events) == 0 {
		return [][]domain.Event{nil}
	}
	var orders [][]domain.Event
	for i, first := range events {
		for _, rest := range ordersOf(slices.Delete(slices.Clone(events), i, i+1)) {
			orders = append(orders, append([]domain.Event{first}, rest...))
		}
	}
	return orders
}

func TestApply_ASubagentRunsWhenItsNewestHookIsAStart(t *testing.T) {
	start := func(sec int) domain.Event { return subagentHook(sec, "SubagentStart", "agent-1") }
	stop := func(sec int) domain.Event { return subagentHook(sec, "SubagentStop", "agent-1") }
	for name, tt := range map[string]struct {
		hooks []domain.Event
		want  int
	}{
		"a start that arrives late, twice":      {[]domain.Event{stop(20), start(10), start(10)}, 0},
		"a start of the moment that it stopped": {[]domain.Event{stop(20), start(20)}, 0},
		"a stop of the moment that it started":  {[]domain.Event{start(20), stop(20)}, 0},
		"resumed":                               {[]domain.Event{start(10), stop(20), start(30)}, 1},
		"resumed after a late start":            {[]domain.Event{stop(20), start(10), start(30)}, 1},
		"resumed, its first start never seen":   {[]domain.Event{stop(20), start(30)}, 1},
		"resumed, and stopped again":            {[]domain.Event{stop(20), start(30), stop(40)}, 0},
		"resumed, and the start late":           {[]domain.Event{start(10), stop(20), stop(40), start(30)}, 0},
		"resumed, and the first stop late":      {[]domain.Event{start(10), start(30), stop(20)}, 1},
		"the first stop later than the second":  {[]domain.Event{stop(40), stop(20), start(30)}, 0},
		"a whole run seen after the next stop":  {[]domain.Event{start(10), stop(40), stop(20), start(30)}, 0},
		"resumed, and the first start late":     {[]domain.Event{start(30), start(10), stop(20)}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			got := applyAll(working(), tt.hooks...)
			if got.Subagents != tt.want {
				t.Errorf("Subagents = %d, want %d", got.Subagents, tt.want)
			}
		})
	}
}

func TestApply_AStopWithoutAnIDLeavesTheOnesWithIDs(t *testing.T) {
	s := applyAll(working(), subagentHook(10, "SubagentStart", "agent-1"), hook(11, "SubagentStop"))
	if s.Subagents != 1 {
		t.Fatalf("Subagents = %d, want agent-1 still counted", s.Subagents)
	}

	s = domain.Apply(s, subagentHook(20, "SubagentStop", "agent-1"))
	if s.Subagents != 0 {
		t.Errorf("Subagents = %d after agent-1 stopped, want 0", s.Subagents)
	}
}

func TestSubagentIDs_SurviveARestore(t *testing.T) {
	before := applyAll(working(),
		subagentHook(10, "SubagentStart", "agent-1"),
		subagentHook(11, "SubagentStart", "agent-2"),
		subagentHook(12, "SubagentStop", "agent-3"),
	)
	kept := before.SubagentIDs()
	if want := (domain.SubagentIDs{
		Running: []domain.SeenSubagent{{ID: "agent-1", At: at(10)}, {ID: "agent-2", At: at(11)}},
		Stopped: []domain.SeenSubagent{{ID: "agent-3", At: at(12)}},
		Carried: []domain.SeenSubagent{},
	}); !reflect.DeepEqual(kept, want) {
		t.Fatalf("SubagentIDs() = %+v, want %+v", kept, want)
	}

	restored := domain.Session{ID: before.ID, Dir: before.Dir, State: before.State, StateAt: before.StateAt, Subagents: before.Subagents}
	restored = restored.WithSubagentIDs(kept)
	restored = applyAll(restored,
		subagentHook(20, "SubagentStop", "agent-1"),
		subagentHook(21, "SubagentStart", "agent-2"),
		subagentHook(9, "SubagentStart", "agent-3"),
	)
	if restored.Subagents != 1 {
		t.Fatalf("Subagents = %d, want 1: agent-1 stopped, agent-2 already counts and agent-3 stopped after that start", restored.Subagents)
	}
	restored = applyAll(restored, subagentHook(10, "SubagentStop", "agent-2"), subagentHook(23, "SubagentStart", "agent-3"))
	if restored.Subagents != 2 {
		t.Errorf("Subagents = %d, want 2: that stop is older than agent-2's start, and agent-3 was resumed", restored.Subagents)
	}
	if want := (domain.SubagentIDs{
		Running: []domain.SeenSubagent{{ID: "agent-2", At: at(21)}, {ID: "agent-3", At: at(23)}},
		Stopped: []domain.SeenSubagent{{ID: "agent-1", At: at(20)}},
		Carried: []domain.SeenSubagent{},
	}); !reflect.DeepEqual(restored.SubagentIDs(), want) {
		t.Errorf("SubagentIDs() = %+v, want %+v: each of them once", restored.SubagentIDs(), want)
	}
}

func TestSubagentIDs_RestoreKeepsTheSetsSound(t *testing.T) {
	var many []domain.SeenSubagent
	for i := range 40 {
		many = append(many, domain.SeenSubagent{ID: fmt.Sprintf("agent-%d", i), At: at(i)})
	}
	s := domain.Session{Subagents: 1}.WithSubagentIDs(domain.SubagentIDs{
		Running: []domain.SeenSubagent{{ID: "agent-a"}, {}, {ID: "agent-a"}, {ID: "agent-b"}},
		Stopped: many,
	})

	got := s.SubagentIDs()
	if want := []domain.SeenSubagent{{ID: "agent-a"}, {ID: "agent-b"}}; !reflect.DeepEqual(got.Running, want) {
		t.Errorf("running %+v, want %+v: empty and repeated IDs are left out", got.Running, want)
	}
	if want := many[8:]; !reflect.DeepEqual(got.Stopped, want) {
		t.Errorf("stopped %+v, want the newest 32 %+v", got.Stopped, want)
	}
	if s.Subagents != 2 {
		t.Errorf("Subagents = %d, want 2: every running ID counts", s.Subagents)
	}
}
