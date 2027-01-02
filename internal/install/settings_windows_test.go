package install_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/deadlinetest"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// Settings that change while Apply waits for whoever has them open leave a
// backup of what they held, which the error names.
func TestApply_NamesTheBackupOfSettingsThatChangedMeanwhile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	settings := readSettings(t, path)
	editor, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = editor.Close() })

	var backup string
	deadlinetest.Waited(t, func() {
		time.AfterFunc(150*time.Millisecond, func() {
			_, _ = editor.WriteAt([]byte(`{"model": "nova"}`), 0)
			_ = editor.Close()
		})
		backup, err = install.Apply(context.Background(), settings, []byte(`{}`), applyTime)
	})

	want := path + ".loadline-20261121-093005.bak"
	assertRefusal(t, "Apply", err, path+": the settings file changed after it was read (what it held before is kept in "+want+")",
		install.ErrChangedSincePlan, fileedit.ErrChangedSincePlan)
	if backup != want {
		t.Errorf("backup = %q, want %q", backup, want)
	}
}

// What fileedit says that it leaves is said of settings as well: the new
// file with the token in it, which a virus scanner may keep open.
func TestApply_NamesEverythingThatStaysBesideSettingsThatChanged(t *testing.T) {
	dir := pathtest.RealTempDir(t)
	path := filepath.Join(dir, "settings.json")
	original := []byte(`{"model": "opus"}`)
	filetest.Write(t, path, original)
	settings := readSettings(t, path)
	reader, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })

	var temp string
	deadlinetest.Waited(t, func() {
		time.AfterFunc(50*time.Millisecond, func() {
			found, err := filepath.Glob(filepath.Join(dir, ".settings.json.loadline-*.tmp"))
			if err != nil || len(found) != 1 {
				t.Errorf("temporary files = %q, %v; want one", found, err)
				return
			}
			temp = found[0]
			scanner, err := os.Open(temp)
			if err != nil {
				t.Error(err)
				return
			}
			t.Cleanup(func() { _ = scanner.Close() })
			_ = reader.Close()
			if err := os.WriteFile(path, []byte(`{"model": "sonnet"}`), 0o600); err != nil {
				t.Error(err)
			}
		})
		_, err = install.Apply(context.Background(), settings, []byte(`{}`), applyTime)
	})

	assertRefusal(t, "Apply", err, path+": the settings file changed after it was read (the text that was to replace it is still in "+temp+
		", which could not be removed; delete that file, as it may hold a secret; what it held before is kept in "+path+".loadline-20261121-093005.bak)",
		install.ErrChangedSincePlan, fileedit.ErrChangedSincePlan)
}
