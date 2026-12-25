package accountsetup

// Sharing says how much an account's folder shares with the main account's.
type Sharing uint8

const (
	// SharingDefault is the main account's folder itself.
	SharingDefault Sharing = iota
	// SharingShared is a folder that shares everything Plan sets up.
	SharingShared
	// SharingIncomplete is one that shares some of it.
	SharingIncomplete
	// SharingOwnFiles is one that shares nothing.
	SharingOwnFiles
	// SharingMissing says that there is no such folder.
	SharingMissing
)

// Classify says how much folder, an absolute path, shares with ~/.claude in
// home, and changes nothing. What cannot be read does not count as shared.
func Classify(_, _ string, _ FS) Sharing {
	return SharingMissing + 1
}
