package fsperm_test

import (
	"errors"
	"io/fs"
)

// leafOf returns why a stat failed, in the system's words and without the path,
// as a refusal of MovableAncestor quotes it. Taking it from rootcause, as the
// product does, would prove nothing.
func leafOf(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
