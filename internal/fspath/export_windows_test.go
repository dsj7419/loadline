package fspath

import (
	"testing"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/vartest"
)

// RefuseTheNewerDeletion makes the system refuse the newer way to delete what is
// open for the rest of the test, as some file systems do, and returns how often it
// did.
func RefuseTheNewerDeletion(t *testing.T) (refused *int) {
	t.Helper()
	previous, refused := setFileInformation, new(int)
	vartest.Set(t, &setFileInformation, func(handle windows.Handle, class uint32, buf *byte, size uint32) error {
		if class == windows.FileDispositionInfoEx {
			*refused++
			return windows.ERROR_INVALID_PARAMETER
		}
		return previous(handle, class, buf, size)
	})
	return refused
}
