package store

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/domain"
)

// With this many rows some pages are emptied as a whole, and others keep a row
// beside the deleted ones. Each row is written again as it grows, as a server
// does, which leaves older copies of it behind.
func TestSQLite_OverwritesWhatItDeletes(t *testing.T) {
	const email, folder = "gone@example.com", "/work/opal-ferry"
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "loadline.db")
	s := openHistory(t, path)
	cut := crashT0.Add(time.Hour)
	for round := range 5 {
		for i := range 200 {
			account := domain.Account{Dir: domain.ConfigDir(fmt.Sprintf("/home/dev/.claude-%d", i)), Email: email, Org: fmt.Sprintf("%0*d", 30*round+1, i)}
			session := domain.NewSession(domain.SessionID(fmt.Sprintf("s%d", i)), account.Dir, crashT0)
			session.ProjectDir, session.EndReason = folder, account.Org
			session.State, session.StateAt = domain.StateEnded, crashT0
			if i%50 == 0 {
				account.Email, session.ProjectDir, session.LastSeenAt = "kept@example.com", "/work/kept", cut
			}
			if err := s.UpsertAccount(ctx, account); err != nil {
				t.Fatal(err)
			}
			if err := s.UpsertSession(ctx, session); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, text := range []string{email, folder} {
		if len(filesWith(t, path, text)) == 0 {
			t.Fatalf("the history holds no %s to begin with; the test would prove nothing", text)
		}
	}

	if err := s.ForgetAccounts(ctx, cut); err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(ctx, cut); err != nil {
		t.Fatal(err)
	}
	if kept := loadAll(t, s); len(kept.Accounts) != 4 || len(kept.Sessions) != 4 {
		t.Fatalf("the history keeps %d accounts and %d sessions, want the 4 of each in use", len(kept.Accounts), len(kept.Sessions))
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	for _, text := range []string{email, folder} {
		if found := filesWith(t, path, text); len(found) != 0 {
			t.Errorf("%v still hold %s", found, text)
		}
	}
}
