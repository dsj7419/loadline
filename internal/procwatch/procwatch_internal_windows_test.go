package procwatch

import (
	"errors"
	"testing"

	"golang.org/x/sys/windows"
)

// openProcessAnswers is an OpenProcess that always answers err.
func openProcessAnswers(err error) func(uint32, bool, uint32) (windows.Handle, error) {
	return func(uint32, bool, uint32) (windows.Handle, error) { return 0, err }
}

// A process Windows will not let be watched is told apart from a failure,
// keeping the cause.
func TestWatchExit_AProcessThatCannotBeOpenedIsUnwatched(t *testing.T) {
	process, err := watch(4242, openProcessAnswers(windows.ERROR_ACCESS_DENIED))

	if process != nil || !errors.Is(err, ErrCannotWatch) || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		t.Errorf("watch = %v, %v; want ErrCannotWatch, keeping the cause", process, err)
	}
}

// A process Windows knows nothing of has exited.
func TestWatchExit_AProcessWindowsDoesNotKnowHasExited(t *testing.T) {
	process, err := watch(4242, openProcessAnswers(windows.ERROR_INVALID_PARAMETER))
	if err != nil {
		t.Fatalf("watch = %v", err)
	}
	defer process.Close()
	if exited, err := process.Exited(); !exited || err != nil {
		t.Errorf("exited = %v, %v; want true", exited, err)
	}
}
