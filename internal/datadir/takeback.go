package datadir

import (
	"os"
	"path/filepath"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
)

// takeBackDataDir offers to take back dir, the data directory, with all it
// holds, which takes back each of Loadline's files and folders at once, when
// owner, who owns dir or something in it, is an account this computer no
// longer has, dir is in the user's profile, and takeown /r would reach
// nothing but what dir holds (holdsOnlyLoadlines), which it walks dir to
// tell only then. Otherwise it offers reported alone, what the report
// names: dir itself, or the file or folder in it that owner owns, which is
// what taking back changes.
func takeBackDataDir(owner fsperm.Owner, dir, reported string) string {
	// No walk of the data directory for an owner that is offered nothing,
	// or for a data directory outside the profile, which takeBack would
	// offer nothing for with all it holds.
	if !owner.Gone {
		return ""
	}
	if held, err := fspath.Resolved(dir); err == nil {
		if in, err := inProfile(held); err == nil && in && holdsOnlyLoadlines(dir) {
			return takeBack(owner, dir, true)
		}
	}
	return takeBack(owner, reported, false)
}

// takeBack offers the command that takes path back for the user
// (takeBackAdvice), and when recursive is set, all it holds too, when owner,
// who owns it or what it holds, is an account this computer no longer has,
// and path is in the user's profile, or returns "". Only then is it surely
// the user's: what an account that may still exist owns, or what is outside
// the profile, may be someone else's, which the user must not take.
//
// The command names path as the system resolves it (fspath.Resolved), every
// link followed and each short name in full, which is where the profile is
// asked about, and what takeown then takes, whatever link or short name the
// path as given holds, and the offer calls it a folder or a file, as it is.
// A path that cannot be resolved, placed or looked at is offered nothing,
// and the report stands as it is.
func takeBack(owner fsperm.Owner, path string, recursive bool) string {
	if !owner.Gone {
		return ""
	}
	held, err := fspath.Resolved(path)
	if err != nil {
		return ""
	}
	if in, err := inProfile(held); err != nil || !in {
		return ""
	}
	what := aFolderAndAllItHolds
	if !recursive {
		entry, err := inspect(held)
		if err != nil {
			return ""
		}
		what = aFolder
		if !entry.Folder {
			what = aFile
		}
	}
	return takeBackAdvice(held, what)
}

// taken is what a take-back command takes, which its offer names.
type taken uint8

const (
	// aFolder is a folder alone.
	aFolder taken = iota
	// aFolderAndAllItHolds is a folder and everything below it (/r).
	aFolderAndAllItHolds
	// aFile is a file.
	aFile
)

// holdsOnlyLoadlines reports whether takeown /r, given dir, the data
// directory, would take nothing but what dir holds. takeown /r goes into
// every folder below the one it is given, through a junction or a symbolic
// link to wherever that leads, and takes each file it comes to under all of
// its names, which a hard link can put anywhere else. So dir must hold
// nothing at its top but Loadline's own entries and the files the system
// leaves (foreignEntry), and nothing anywhere below it may be a reparse
// point of any kind or a file with a name outside dir. That covers what the
// browser keeps in its profile, which the checks of Loadline's own files do
// not go into (ownPaths), and the files Loadline is still writing, which
// they judge by their names in their own folder alone (judgeTemporary), and
// only after the check of the folders above, which offers to take back the
// data directory itself, has reported. A folder the user may not list could
// hold either, and so could whatever cannot be read, so each of those counts
// as one too. It lists folders and looks at each entry's attributes alone:
// it reads no file's content and changes nothing.
func holdsOnlyLoadlines(dir string) bool {
	if foreign, err := foreignEntry(dir); err != nil || foreign != "" {
		return false
	}
	names := fileNames{has: map[fspath.FileID]uint64{}, reached: map[fspath.FileID]uint64{}}
	if !names.walk(dir) {
		return false
	}
	for id, has := range names.has {
		if names.reached[id] != has {
			return false
		}
	}
	return true
}

// fileNames counts, for each file a walk comes to, how many names it has
// and by how many of them the walk came to it.
type fileNames struct {
	has, reached map[fspath.FileID]uint64
}

// walk goes through everything below folder, without following a link,
// and counts each file's names. It reports false at the first reparse point,
// folder it cannot list, or path it cannot look at.
func (n fileNames) walk(folder string) bool {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return false
	}
	for _, listed := range entries {
		path := filepath.Join(folder, listed.Name())
		entry, err := inspect(path)
		if err != nil || entry.Reparse != fspath.NotReparse {
			return false
		}
		if entry.Folder {
			if !n.walk(path) {
				return false
			}
			continue
		}
		n.has[entry.ID] = entry.Names
		n.reached[entry.ID]++
	}
	return true
}

// takeBackAdvice ends the report of path, a folder that an account this
// computer no longer has owns, or whose files it owns, or such a file
// itself, with what takes back what, which the offer names a folder or a
// file as it is: the command to paste into Command Prompt or PowerShell,
// with the path in double quotes. A path that either would read as another
// there, or a terminal would show otherwise than it is (fsperm.PasteUnsafe),
// is given the tool's name instead, and no command that would act on
// something other than what it seems to name. Only Windows tells that an
// account is gone, so the offer is made on Windows alone; a shell of macOS
// or Linux would need a backslash kept out of the command too, as the
// advice for a folder Loadline cannot let its user back into does there
// (fsperm.ResetAdvice).
func takeBackAdvice(path string, what taken) string {
	noun := "folder"
	if what == aFile {
		noun = "file"
	}
	lead := "; it belongs to an account this computer no longer has, as after a profile was moved or restored: if the " + noun + " is yours, "
	if fsperm.PasteUnsafe(path) {
		which := path
		if what == aFolderAndAllItHolds {
			which += " and all it holds"
		}
		return lead + "take ownership of " + which + " with takeown and then run loadline install"
	}
	command := `takeown /f "` + path + `"`
	if what == aFolderAndAllItHolds {
		command += " /r"
	}
	return lead + "run " + command + " and then loadline install"
}
