package filehold_test

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
)

// Every way of looking at a file whose deletion is pending is refused in a
// way Transient takes for one that may pass, and once the file is gone, the
// answer is that it does not exist, which is no refusal.
func TestTransient_IsHowWindowsRefusesAFileBeingDeleted(t *testing.T) {
	going := filepath.Join(t.TempDir(), ".token-1234")
	filetest.Write(t, going, []byte("x"))
	release := fspermtest.DeletePending(t, going)

	_, inspectErr := fspath.Inspect(going)
	_, exposureErr := fsperm.Exposure(going)
	for name, err := range map[string]error{
		"Inspect":       inspectErr,
		"Exposure":      exposureErr,
		"ClearExplicit": fsperm.ClearExplicit(going),
	} {
		if !filehold.Transient(err) {
			t.Errorf("%s of a file being deleted = %v, want a refusal Transient takes", name, err)
		}
	}

	release()
	_, err := fspath.Inspect(going)
	if !errors.Is(err, fs.ErrNotExist) || filehold.Transient(err) {
		t.Errorf("Inspect of the deleted file = %v, want fs.ErrNotExist, which is not transient", err)
	}
}

func TestTransient_TakesOnlyARefusalThatMayPass(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want bool
	}{
		"access denied":            {&fs.PathError{Op: "open", Path: "token", Err: windows.ERROR_ACCESS_DENIED}, true},
		"sharing violation":        {fmt.Errorf("read the access list of token: %w", windows.ERROR_SHARING_VIOLATION), true},
		"not found":                {&fs.PathError{Op: "open", Path: "token", Err: windows.ERROR_FILE_NOT_FOUND}, false},
		"invalid parameter":        {windows.ERROR_INVALID_PARAMETER, false},
		"an error of another kind": {errors.New("access denied"), false},
		"none":                     {nil, false},
	} {
		if got := filehold.Transient(tt.err); got != tt.want {
			t.Errorf("%s: Transient(%v) = %t, want %t", name, tt.err, got, tt.want)
		}
	}
}

// Held takes the three ways Windows refuses to rename over, or open, a file
// another process holds: a sharing violation, a lock violation and the access
// denied a rename over a file a reader holds open fails with. It leaves every
// other error alone.
func TestHeld_TakesEveryRefusalThatComesFromAHold(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want bool
	}{
		"sharing violation":        {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_SHARING_VIOLATION}, true},
		"lock violation":           {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_LOCK_VIOLATION}, true},
		"access denied":            {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_ACCESS_DENIED}, true},
		"not found":                {&fs.PathError{Op: "rename", Path: "token", Err: windows.ERROR_FILE_NOT_FOUND}, false},
		"invalid parameter":        {windows.ERROR_INVALID_PARAMETER, false},
		"an error of another kind": {errors.New("sharing violation"), false},
		"none":                     {nil, false},
	} {
		if got := filehold.Held(tt.err); got != tt.want {
			t.Errorf("%s: Held(%v) = %t, want %t", name, tt.err, got, tt.want)
		}
	}
}
