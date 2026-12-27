// Package rootcause finds what an error comes down to, for a message that
// already names the file and needs only the reason.
package rootcause

import "errors"

// Of returns the error at the end of err's chain, such as the system's own
// answer, without the paths that its wrappers add: one of them can be a
// temporary name, which says nothing to anyone. It stops at a message around
// several errors, since that can hold advice that none of them gives.
func Of(err error) error {
	for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(err) {
		err = inner
	}
	return err
}
