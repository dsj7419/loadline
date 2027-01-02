package install_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/jsonedit"
)

var applyTime = time.Date(2026, 11, 21, 9, 30, 5, 0, time.UTC)

// The whole text of each refusal, as install, uninstall and doctor print it
// after the file's path. Revert minds only what the file must be to be edited
// at all, not what hooks and env hold.
func TestPlanAndRevert_SayWhatIsWrongWithTheSettings(t *testing.T) {
	for _, tc := range []struct {
		name, settings, want string
		planOnly             bool
	}{
		{name: "not JSON", settings: `{"model": `, want: "unusable settings file: it is not valid JSON"},
		{name: "too deep", settings: nested(513), want: "unusable settings file: it nests more than 512 levels deep"},
		{name: "not an object", settings: `[]`, want: "unusable settings file: it must hold a JSON object"},
		{
			name:     "a key twice at the top level",
			settings: `{"model": "opus", "model": "sonnet"}`,
			want:     `unusable settings file: the top level has the key "model" more than once, and Claude Code reads only the last`,
		},
		{
			name:     "a key twice further down",
			settings: `{"hooks": {"Stop": [{"hooks": [{"type": "command", "type": "command"}]}]}}`,
			want:     `unusable settings file: hooks.Stop[0].hooks[0] has the key "type" more than once, and Claude Code reads only the last`,
		},
		{name: "hooks of the wrong type", settings: `{"hooks": []}`, want: "unusable settings file: hooks must be an object", planOnly: true},
		{name: "an event of the wrong type", settings: `{"hooks": {"Stop": {}}}`, want: "unusable settings file: hooks.Stop must be an array", planOnly: true},
		{name: "env of the wrong type", settings: `{"env": "OTEL"}`, want: "unusable settings file: env must be an object", planOnly: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := install.Plan([]byte(tc.settings), options(claudeshell.Bash))
			assertRefusal(t, "Plan", err, tc.want, install.ErrInvalidSettings, jsonedit.ErrInvalid)
			if tc.planOnly {
				return
			}
			_, _, err = install.Revert([]byte(tc.settings), goldenExe, goldenPort)
			assertRefusal(t, "Revert", err, tc.want, install.ErrInvalidSettings, jsonedit.ErrInvalid)
		})
	}
}

// assertRefusal fails t unless err reads want and is each of kinds.
func assertRefusal(t *testing.T, call string, err error, want string, kinds ...error) {
	t.Helper()

	if err == nil || err.Error() != want {
		t.Errorf("%s err = %v, want %s", call, err, want)
	}
	for _, kind := range kinds {
		if !errors.Is(err, kind) {
			t.Errorf("%s err = %v, which is not the error %q", call, err, kind)
		}
	}
}

// readSettings reads the settings file at path as a command does before it edits
// it.
func readSettings(t *testing.T, path string) fileedit.File {
	t.Helper()
	settings, err := fileedit.ReadWhenFree(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return settings
}

func TestApply_SaysThatTheSettingsFileChanged(t *testing.T) {
	planned, edited := []byte(`{"model": "opus"}`), []byte(`{"model": "sonnet"}`)
	for _, tc := range []struct {
		name     string
		original []byte
		onDisk   []byte // nil for no file
	}{
		{name: "edited", original: planned, onDisk: edited},
		{name: "deleted", original: planned},
		{name: "created", onDisk: edited},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "settings.json")
			if tc.original != nil {
				filetest.Write(t, path, tc.original)
			}
			settings := readSettings(t, path)
			if tc.onDisk != nil {
				filetest.Write(t, path, tc.onDisk)
			} else {
				filetest.Remove(t, path)
			}

			backup, err := install.Apply(t.Context(), settings, []byte(`{}`), applyTime)

			assertRefusal(t, "Apply", err, path+": the settings file changed after it was read", install.ErrChangedSincePlan, fileedit.ErrChangedSincePlan)
			if backup != "" {
				t.Errorf("backup = %q, want none", backup)
			}
		})
	}
}

func TestApply_WritesAndReportsTheBackup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original, out := []byte(`{"model": "opus"}`), []byte(`{}`)
	filetest.Write(t, path, original)

	backup, err := install.Apply(t.Context(), readSettings(t, path), out, applyTime)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if want := path + ".loadline-20261121-093005.bak"; backup != want {
		t.Errorf("backup = %s, want %s", backup, want)
	}
	if got := filetest.Read(t, path); !bytes.Equal(got, out) {
		t.Errorf("the settings file holds %s, want %s", got, out)
	}
}

func TestApply_SaysThatASecondHasNoBackupNameLeft(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	filetest.Write(t, path+".loadline-20261121-093005.bak", original)
	for n := 2; n <= 100; n++ {
		filetest.Write(t, fmt.Sprintf("%s.loadline-20261121-093005-%d.bak", path, n), original)
	}

	_, err := install.Apply(t.Context(), readSettings(t, path), []byte(`{}`), applyTime)

	assertRefusal(t, "Apply", err, "create backup of "+path+": 100 backups from this second already exist")
}

func TestApply_SaysThatTheSettingsFileCannotBeRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	settings := readSettings(t, path)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	_, cause := os.ReadFile(path)

	_, err := install.Apply(t.Context(), settings, []byte(`{}`), applyTime)

	assertRefusal(t, "Apply", err, "read "+path+": "+cause.Error())
}
