package datadir

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/vartest"
)

func TestDroppedSpoolNote(t *testing.T) {
	for _, tt := range []struct {
		dropped int
		want    string
	}{
		{0, ""},
		{1, "1 waiting hook event was dropped"},
		{2, "2 waiting hook events were dropped"},
	} {
		got := droppedSpoolNote(tt.dropped)
		if tt.want == "" && got != "" {
			t.Errorf("droppedSpoolNote(%d) = %q, want nothing", tt.dropped, got)
		}
		if tt.want != "" && !strings.Contains(got, tt.want) {
			t.Errorf("droppedSpoolNote(%d) = %q, want it to contain %q", tt.dropped, got, tt.want)
		}
	}
}

// A file can have the place of the data directory, or of any folder above it. That is
// what the user hears first, and not who could move it aside.
func TestDataDirectory_IsRefusedForAFileInItsPlace(t *testing.T) {
	for name, below := range map[string]string{
		"of the directory":         "",
		"of the folder that holds": "loadline",
		"of one further up":        filepath.Join("new", "loadline"),
	} {
		t.Run(name, func(t *testing.T) {
			top := pathtest.PrivateTop(t)
			file := filepath.Join(top, "notes.txt")
			if err := os.WriteFile(file, []byte("notes"), 0o600); err != nil {
				t.Fatal(err)
			}
			vartest.Set(t, &movableAncestor, func(string, string) (fsperm.Movable, error) {
				return fsperm.Movable{Folder: file, Problem: file + " lets others delete or rename it"}, nil
			})
			dir := filepath.Join(file, below)
			want := file + " is not a folder, so Loadline's files cannot be kept there: move it away, or set LOADLINE_HOME to a new folder"
			for name, run := range map[string]func() error{
				"Check":  func() error { return problemError(Check(dir, top)) },
				"Verify": func() error { return Verify(dir, top) },
				"Secure": func() error { _, err := Secure(dir, top); return err },
				"Make":   func() error { return Make(dir) },
			} {
				if err := run(); err == nil || err.Error() != want {
					t.Errorf("%s = %v; want %q", name, err, want)
				}
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != "notes" {
				t.Errorf("the file holds %q, %v; want it left as it was", got, err)
			}
		})
	}
}
