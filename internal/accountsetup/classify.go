package accountsetup

import (
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/pathkey"
)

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
	// SharingUnknown is a folder that Loadline cannot look at.
	SharingUnknown
)

// Classify says how much folder, an absolute path, shares with ~/.claude in
// home, and changes nothing. What cannot be read in it does not count as shared.
func Classify(home, folder string, fsys FS) Sharing {
	main := filepath.Join(home, mainDir)
	if pathkey.Key(folder) == pathkey.Key(main) || leadToOne(fsys, folder, main) {
		return SharingDefault
	}
	entry, err := fsys.Follow(folder)
	switch {
	case errors.Is(err, fs.ErrNotExist) || err == nil && !entry.Folder:
		return SharingMissing
	case err != nil:
		return SharingUnknown
	}
	shared, all := 0, 0
	count := func(isShared bool) {
		all++
		if isShared {
			shared++
		}
	}
	for _, name := range append([]string{historyFile}, SharedDirs...) {
		count(leadToOne(fsys, filepath.Join(folder, name), filepath.Join(main, name)))
	}
	memory, err := sharesMemory(fsys, main, folder)
	count(err == nil && memory)
	switch shared {
	case all:
		return SharingShared
	case 0:
		return SharingOwnFiles
	}
	return SharingIncomplete
}
