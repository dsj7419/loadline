package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/install"
)

// The whole of what install and uninstall say when the settings change while
// they wait for the program that has them open: what happened, that nothing
// was written, where the earlier settings are and what to do.
func TestWriteEdits_SaysWhereTheBackupOfChangedSettingsIs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, []byte(`{"model": "opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := fileedit.ReadWhenFree(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	editor, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = editor.Close() })
	edit := settingsEdit{
		file: file, out: []byte(`{}`),
		changes: []install.Change{{Action: install.ActionAdd, Path: "hooks.Stop"}},
	}

	var said bytes.Buffer
	synctest.Test(t, func(*testing.T) {
		time.AfterFunc(150*time.Millisecond, func() {
			_, _ = editor.WriteAt([]byte(`{"model": "nova"}`), 0)
			_ = editor.Close()
		})
		err = writeEdits(context.Background(), console.NewPrinter(&said), []settingsEdit{edit}, ifInterrupted{})
	})

	if err == nil {
		t.Fatal("writeEdits wrote over settings that had changed")
	}
	got := regexp.MustCompile(`\d{8}-\d{6}`).ReplaceAllString(err.Error(), "<time>")
	want := path + ": the settings file changed after it was read (what it held before is kept in " + path +
		".loadline-<time>.bak); nothing was written to it, so run the command again"
	if got != want {
		t.Errorf("writeEdits = %q, want %q", got, want)
	}
	if said.Len() != 0 {
		t.Errorf("writeEdits printed %q, want nothing about an edit it did not make", &said)
	}
}
