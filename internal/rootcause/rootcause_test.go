package rootcause_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"testing"

	"github.com/dsj7419/loadline/internal/rootcause"
)

func TestOf(t *testing.T) {
	denied, full := errors.New("permission denied"), errors.New("no space left on device")
	write := &fs.PathError{Op: "write", Path: "settings.json.tmp-123", Err: full}
	rename := &os.LinkError{Op: "rename", Old: "a", New: "b", Err: denied}
	held := fmt.Errorf("%w in a; close it and try again: %w", errors.New("another program has the new text open"), rename)
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no wrapper":               {denied, "permission denied"},
		"a path error":             {write, "no space left on device"},
		"a wrapped path error":     {fmt.Errorf("write settings.json: %w", write), "no space left on device"},
		"a link error":             {rename, "permission denied"},
		"wrapped, with no path":    {fmt.Errorf("look at x: %w", denied), "permission denied"},
		"a message around several": {fmt.Errorf("replace settings.json: %w", held), held.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rootcause.Of(tc.err).Error(); got != tc.want {
				t.Errorf("Of(%q) = %q, want %q", tc.err, got, tc.want)
			}
		})
	}
}
