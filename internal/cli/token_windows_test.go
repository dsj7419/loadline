package cli_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// Rotate puts the file's name before the reason. The path that Windows gives for
// a file in a folder whose name ends in a dot leads elsewhere, so an edit there
// is refused.
func TestTokenRotate_NamesASettingsFileOnceWhenItsEditIsRefused(t *testing.T) {
	home, _, fake := rotateHome(t)
	recordStartsThatServe(t, home, fake.Port)
	top := pathtest.RealTempDir(t)
	link, target := filepath.Join(top, "link"), filepath.Join(top, "acct.")
	exact := `\\?\` + target
	if err := os.Mkdir(exact, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(exact) })
	filetest.Write(t, filepath.Join(exact, "settings.json"), []byte(headerSettings()))
	fspermtest.Junction(t, link, exact)

	got := run(t, "token", "rotate", "--config-dir", link)

	want := "loadline: " + filepath.Join(link, "settings.json") + ": it could not be written: the system gives " +
		filepath.Join(target, "settings.json") + " as its path, which does not lead to it, so nothing was written to it\n" +
		"loadline: run loadline install with the same --config-dir flags to finish\n"
	if got.code != 1 || got.stderr != want {
		t.Errorf("token rotate = %d, stderr %q; want 1 and %q", got.code, got.stderr, want)
	}
}
