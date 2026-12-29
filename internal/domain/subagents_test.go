package domain_test

import (
	"fmt"
	"reflect"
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

// A subagent's start can reach the server after its stop: the start was
// spooled, because the server did not answer within the hook's 300 ms, and
// the stop was posted directly; the drain delivers the start up to ten
// seconds later. Each hook counts whatever its age, so the count must not
// depend on the order they arrive in.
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

// A session tells up to 32 running subagents apart; more at once are not
// counted. The count then stays true to those it holds.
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

// A session remembers the last 32 stops whose start it has not seen; the
// start of an older one counts as a subagent that is running.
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

// No subagent outlives its session: a stop that arrives after the session
// ended and was reopened is no subagent of the new run.
func TestApply_EndingForgetsTheSubagents(t *testing.T) {
	s := applyAll(working(), subagentHook(10, "SubagentStart", "agent-1"), sessionEnd(20, "other"))
	s = applyAll(s, sessionStart(30, "resume"), subagentHook(40, "SubagentStop", "agent-1"), subagentHook(41, "SubagentStart", "agent-2"))

	if s.Subagents != 1 {
		t.Errorf("Subagents = %d, want 1: agent-2 is running in the reopened session", s.Subagents)
	}
}

// Claude Code resumes a subagent under the ID that it had. Whatever order its
// hooks arrive in, it runs when the newest of them is a start.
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

// A stop without an agent ID is not one of the subagents told apart by ID.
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

// A store keeps a session's subagent IDs with it, so that a session restored
// after a restart still tells its subagents apart.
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
