package fileedit_test

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
)

func TestApply_NamesTheFileThatChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	filetest.Write(t, path, []byte(`{"port": 2}`))

	_, err := fileedit.Apply(t.Context(), path, []byte(`{"port": 1}`), []byte(`{}`), applyTime)

	if want := path + ": the file changed after it was read"; err == nil || err.Error() != want {
		t.Errorf("Apply err = %v, want %s", err, want)
	}
}
