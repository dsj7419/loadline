package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/skiptest"
	"github.com/dsj7419/loadline/internal/waittest"
)

// Claude Code ends with the session, so only a hook that it waits for can report
// the end. Without that report, a session that the list lacks counts as lost.
func TestInstall_ASessionThatIsClosedHasEndedAndIsNotLost(t *testing.T) {
	skiptest.NotInShortRun(t, "it builds two binaries and runs them")
	s := newSandbox(t)
	exe := filepath.Join(s.tree, "build", "loadline"+exeSuffix())
	s.writeConfig(t)
	build(t, s.claude, "./testdata/fakeclaude", "")
	build(t, exe, modulePath+"/cmd/loadline", "-X main.trustFrom="+s.tree)
	writeAgents(t, s)
	s.run(t, exe, "install", "--yes", "--config-dir", s.configDir)
	s.start(t, s.installed(), "serve", "--no-open")
	t.Cleanup(func() { s.stopServer(t) })
	waittest.For(t, "the session to be listed", func() bool {
		_, ok := s.session(t)
		return ok
	})

	s.endSession(t, "prompt_input_exit")

	waittest.For(t, "the session to end", func() bool {
		session, _ := s.session(t)
		return session.State == domain.StateEnded
	})
	session, _ := s.session(t)
	last := session.Timeline[len(session.Timeline)-1]
	if session.Lost || last.State != domain.StateEnded || last.Reason != "prompt_input_exit" {
		t.Errorf("the session is lost: %t, and its timeline ends with %+v; want it ended by its user", session.Lost, last)
	}
}

// endSession plays Claude Code as the session ends for reason: it runs the hooks
// of SessionEnd in the installed settings and waits for them. One in the
// background would be cut off before it has sent anything, so it isn't started.
func (s *sandbox) endSession(t *testing.T, reason string) {
	t.Helper()
	var settings struct {
		Hooks map[string][]struct {
			Hooks []struct {
				Command string
				Args    []string
				Async   bool
			}
		}
	}
	if err := json.Unmarshal(readBytes(t, filepath.Join(s.configDir, "settings.json")), &settings); err != nil {
		t.Fatal(err)
	}
	// Claude Code gives them 1.5 s, which a loaded machine can take to start one.
	ctx, cancel := context.WithTimeout(t.Context(), commandBound)
	defer cancel()
	for _, group := range settings.Hooks["SessionEnd"] {
		for _, hook := range group.Hooks {
			if hook.Async {
				continue
			}
			cmd, err := s.command(ctx, hook.Command, hook.Args...)
			if err != nil {
				t.Fatal(err)
			}
			cmd.Stdin = strings.NewReader(fmt.Sprintf(`{"session_id":%q,"hook_event_name":"SessionEnd","reason":%q}`, upgradeSession, reason))
			if output, err := cmd.CombinedOutput(); err != nil || len(output) != 0 {
				t.Fatalf("the hook of SessionEnd ended with %v and printed %q, want neither an error nor output", err, output)
			}
		}
	}
}
