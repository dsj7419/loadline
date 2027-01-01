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
