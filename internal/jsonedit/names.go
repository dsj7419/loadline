package jsonedit

import (
	"strconv"
	"strings"
	"time"
)

const (
	// loadlineMark stands between the name of the file Apply edits and what
	// tells one of its backups or temporary files from another.
	loadlineMark = ".loadline-"
	// backupTimeLayout stamps backups to the second.
	backupTimeLayout = "20060102-150405"
	backupSuffix     = ".bak"
	tempSuffix       = ".tmp"
	// maxBackupsPerSecond bounds the search for a free backup name.
	maxBackupsPerSecond = 100
)

// IsBackup reports whether name is one that Apply gives a backup of the file
// called base: <base>.loadline-<20060102-150405>.bak, or with -2 to -100 after
// the time for a second one from the same second on. It goes by the name
// alone, letter for letter, so a file that someone else gave such a name counts
// as well, whatever it holds.
func IsBackup(base, name string) bool {
	_, ok := parseBackupName(base, name)
	return ok
}

// IsTemporary reports whether name is one that Apply gives the file it writes
// before it renames it over the one called base: .<base>.loadline-<n>.tmp, where
// n is the number os.CreateTemp chose, of 32 bits. Like IsBackup, it goes by the
// name alone.
func IsTemporary(base, name string) bool {
	rest, ours := strings.CutPrefix(name, tempPrefix(base))
	number, temporary := strings.CutSuffix(rest, tempSuffix)
	n, err := strconv.ParseUint(number, 10, 32)
	return ours && temporary && err == nil && strconv.FormatUint(n, 10) == number
}

// tempPrefix starts the name of each temporary file that Apply writes for the
// file called base.
func tempPrefix(base string) string {
	return "." + base + loadlineMark
}

// backupStamp tells the backups of one file apart: when each was made, to the
// second, and which of that second it is, counting from 1.
type backupStamp struct {
	at time.Time
	n  int
}

// backupName is what Apply calls the backup of file, a name or a path, made as
// stamp says.
func backupName(file string, stamp backupStamp) string {
	name := file + loadlineMark + stamp.at.Format(backupTimeLayout)
	if stamp.n > 1 {
		name += "-" + strconv.Itoa(stamp.n)
	}
	return name + backupSuffix
}

// parseBackupName reads what backupName wrote into name for the file called
// base, and reports whether backupName, for a backup Apply can make, gives just
// that name.
func parseBackupName(base, name string) (backupStamp, bool) {
	rest, ours := strings.CutPrefix(name, base+loadlineMark)
	rest, backup := strings.CutSuffix(rest, backupSuffix)
	if !ours || !backup || len(rest) < len(backupTimeLayout) {
		return backupStamp{}, false
	}
	at, err := time.Parse(backupTimeLayout, rest[:len(backupTimeLayout)])
	if err != nil {
		return backupStamp{}, false
	}
	stamp := backupStamp{at: at, n: 1}
	if number := rest[len(backupTimeLayout):]; number != "" {
		if stamp.n, err = strconv.Atoi(strings.TrimPrefix(number, "-")); err != nil {
			return backupStamp{}, false
		}
	}
	// A number that Apply writes otherwise, as -1, -02 or +2, or without the
	// dash, gives another name.
	return stamp, stamp.n <= maxBackupsPerSecond && backupName(base, stamp) == name
}
