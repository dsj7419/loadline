package domain

// Mismatched reports whether a session of the account running works in a
// project assigned to another account. assigned is the project's account, and
// assignedOK whether it has one.
func Mismatched(running, assigned ConfigDir, assignedOK bool) bool {
	return assignedOK && running != assigned
}
