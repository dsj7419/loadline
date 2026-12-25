package accountsetup

// Removal is what PlanRemoval found.
type Removal struct {
	// Steps are what can be taken out, in order, also when there is a conflict.
	Steps []Step
	// Warnings say what stays, though it has the name of something that
	// Loadline makes.
	Warnings []string
	// Notes say what of Loadline's stays in the account's own files.
	Notes []string
	// Conflicts are what stands where a link belongs and is none, and the links
	// that the main account itself goes through.
	Conflicts []Conflict
}

// PlanRemoval says what to take out so that the account's folder shares nothing
// with the main account's any more, and changes nothing.
func PlanRemoval(Layout, FS) (Removal, error) { return Removal{}, nil }

// Connections is what Ties found.
type Connections struct {
	// Ties say what connects the account's folder with the main account's or
	// another account's.
	Ties []string
	// Elsewhere are the links of the main account that lead to a folder which is
	// in neither of the two.
	Elsewhere []string
}

// Ties looks for what still needs the account's folder or leads out of it.
func Ties(Layout, []string, FS) (Connections, error) { return Connections{}, nil }

// Through returns the links in one folder that lead into another.
func Through(string, string, FS) ([]string, error) { return nil, nil }
