//go:build !windows

package token_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/token"
)

// Install changes no file's mode, so it cannot give back a token whose own mode
// keeps the user out.
func TestReadToken_SaysWhatToDoWithOneThatStaysClosed(t *testing.T) {
	const advice = "; delete it to generate a new token, then run loadline install"
	for name, tt := range map[string]struct {
		shut    func(t *testing.T, path string)
		advised bool
	}{
		"the token":     {shut: func(t *testing.T, path string) { t.Helper(); fspermtest.Unreadable(t, path) }, advised: true},
		"its directory": {shut: func(t *testing.T, path string) { t.Helper(); fspermtest.LockOut(t, filepath.Dir(path)) }},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "token")
			ensureToken(t, path)
			tt.shut(t, path)
			_, denied := os.ReadFile(path)
			want := "read token file: " + denied.Error()
			if tt.advised {
				want += advice
			}

			for command, read := range map[string]func(string) ([]byte, error){"Read": token.Read, "Ensure": token.Ensure} {
				if _, err := read(path); err == nil || err.Error() != want {
					t.Errorf("%s: %v, want %q", command, err, want)
				}
			}
		})
	}
}
