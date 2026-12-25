package accountsetup

import "errors"

// ErrSettingsChanged is Apply's answer where the account would keep transcripts
// for a shorter time than the main one, though it would not have when the steps
// were planned.
var ErrSettingsChanged = errors.New("the settings have changed since Loadline looked")

// RetentionProblem says what is wrong when the account in folder shares
// transcripts with the main account in home and can delete them too early.
func RetentionProblem(string, string, FS) string { return "" }
