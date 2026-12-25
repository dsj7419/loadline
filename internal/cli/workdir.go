package cli

// physicalWorkDir returns the path without links of the folder this process
// works in, and typedWorkDir the one the user went there by. Tests replace
// them.
var physicalWorkDir, typedWorkDir func() (string, error)
