//go:build !windows

package daemon_test

import (
	"os"
	"testing"
)

func TestServe_TakesGroupAndOthersOffTheDataDir(t *testing.T) {
	f := newServeFixture(t)
	data := f.Paths.DataDir
	f.Token()
	if err := os.Chmod(data, 0o755); err != nil {
		t.Fatal(err)
	}

	f.Start()

	if info, err := os.Stat(data); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("%s is %v (%v), want mode 0700", data, info, err)
	}
}
