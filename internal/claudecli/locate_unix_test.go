//go:build !windows

package claudecli

import (
	"errors"
	"testing"
)

// Unix reads an empty entry of PATH as the working folder.
func TestLocate_RefusesWhatAnEmptyPATHEntryFinds(t *testing.T) {
	work, other := t.TempDir(), t.TempDir()
	shimIn(t, work)
	shimIn(t, other)
	for _, l := range lookups {
		t.Run(l.name, func(t *testing.T) {
			t.Chdir(work)
			t.Setenv("PATH", pathOf("", other))
			l.set(t)

			if got, err := Locate(""); got != "" || !errors.Is(err, ErrClaudeInWorkDir) {
				t.Errorf("Locate = %q, %v; want ErrClaudeInWorkDir", got, err)
			}
		})
	}
}
