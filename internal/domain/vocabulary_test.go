package domain_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

func TestHook_StartsProcess(t *testing.T) {
	for _, tc := range []struct {
		name string
		hook domain.Hook
		want bool
	}{
		{"startup", sessionStart(20, "startup"), true},
		{"resume", sessionStart(20, "resume"), true},
		{"clear goes on in the same process", sessionStart(20, "clear"), false},
		{"compact goes on in the same process", sessionStart(20, "compact"), false},
		{"fork begins another session", sessionStart(20, "fork"), false},
		{"no source", sessionStart(20, ""), false},
		{"a subagent's", inSubagent(sessionStart(20, "startup")), false},
		{"another hook", domain.Hook{Name: "SessionEnd", Source: "startup"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.hook.StartsProcess(); got != tc.want {
				t.Errorf("StartsProcess = %v, want %v", got, tc.want)
			}
		})
	}
}

// The states are those of agent-view.md, "Read session state from a script":
// a blocked session waits on its user and goes on once it has its answer.
func TestPoll_Finished(t *testing.T) {
	for bgState, want := range map[string]bool{
		"done": true, "stopped": true, "failed": true,
		"working": false, "blocked": false, "queued": false, "": false,
	} {
		t.Run(bgState, func(t *testing.T) {
			if got := background(20, bgState).Finished(); got != want {
				t.Errorf("Finished = %v, want %v", got, want)
			}
		})
	}
}
