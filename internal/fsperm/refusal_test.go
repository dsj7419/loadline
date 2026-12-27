package fsperm_test

import (
	"errors"
	"io/fs"
)

// leafOf returns the underlying reason of a stat failure without the path it
// already names, matching what MovableAncestor quotes in a folder-cannot-be-
// looked-at refusal. A test builds the expected sentence from this rather than
// hard-coding an OS- and locale-specific message.
// Taking it from rootcause, as the product does, would prove nothing.
func leafOf(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
