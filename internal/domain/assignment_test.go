package domain_test

import (
	"testing"

	"github.com/dsj7419/loadline/internal/domain"
)

func TestMismatched(t *testing.T) {
	const (
		main domain.ConfigDir = "/home/example/.claude"
		b    domain.ConfigDir = "/home/example/.claude-b"
	)
	for _, tc := range []struct {
		name              string
		running, assigned domain.ConfigDir
		assignedOK        bool
		want              bool
	}{
		{name: "assigned to the account it runs in", running: main, assigned: main, assignedOK: true},
		{name: "assigned to another account", running: b, assigned: main, assignedOK: true, want: true},
		{name: "assigned to another account, the other way round", running: main, assigned: b, assignedOK: true, want: true},
		{name: "assigned to none", running: b},
		{name: "assigned to none, with an account left over", running: b, assigned: main},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := domain.Mismatched(tc.running, tc.assigned, tc.assignedOK); got != tc.want {
				t.Errorf("Mismatched(%q, %q, %t) = %t, want %t", tc.running, tc.assigned, tc.assignedOK, got, tc.want)
			}
		})
	}
}
