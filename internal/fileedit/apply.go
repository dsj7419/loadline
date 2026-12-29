// Package fileedit replaces a file that somebody else may be reading or changing,
// and keeps a copy of the one it replaced.
package fileedit

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/rootcause"
)

// ErrChangedSincePlan means the file no longer holds the bytes an edit was
// planned from, so applying the edit would lose someone else's.
var ErrChangedSincePlan = errors.New("the file changed after it was read")

const (
	// newFileMode keeps a file that Apply creates private, as it may hold a
	// secret.
	newFileMode fs.FileMode = 0o600
	// keptBackups is how many of its backups of a file Apply keeps. Each
	// holds whatever secret the file held, so they are not kept for ever.
	keptBackups = 3
	// leftoverAge is how old one of Apply's temporary files must be before
	// another Apply takes it for the leftover of one that crashed. A younger
	// one may belong to an Apply that is still writing.
	leftoverAge = time.Hour
)

// finalPath is fspath.FinalPath. Tests replace it: no file system at hand
// leaves the system unable to say where a file is.
var finalPath = fspath.FinalPath

// Apply writes out to the file at path, if it still holds original; an empty
// original means the file did not exist when it was read. Otherwise it returns
// ErrChangedSincePlan and writes nothing to the file.
//
// It first copies the current file to <path>.loadline-<20060102-150405>.bak,
// never overwriting an earlier backup, and returns that backup's path. It then
// writes out to a temporary file in the same directory, checks once more that
// the file still holds original, and renames the temporary file over it, so
// readers see either the old file or the new, never a mix. A file that is a
// symlink stays one: the file it points to is replaced. Temporary files that
// an earlier, crashed Apply left beside the file are removed once they are an
// hour old, and once the file is written, only the newest three of its backups
// are kept, the one Apply has just made among them. Both go by the name alone
// (IsTemporary, IsBackup).
//
// On Windows, where a file that a program has open cannot be replaced, Apply
// waits up to two seconds for it to be let go, and as long before that for one
// that it cannot read (ReadWhenFree). It checks the file again before every
// try, and leaves whoever had it open time to write it back. Even so, that
// program can write in the instant between a check and the rename, or just
// after it, and then one of the two changes is lost. Once ctx ends, Apply waits
// no longer and returns ErrInterrupted. An edit that need not wait runs to its
// end.
//
// An edit that fails removes its backup if the file still holds what the
// backup does. If the file has changed, if path leads to another by now, or if
// it cannot be read, the backup may be the only copy of that, so it stays. The
// error is a LeftoverError that names each file that stays, also one that Apply
// could not remove, and Apply returns the backup's path with it.
//
// The new file and the backup may hold a secret. On macOS and Linux both have
// the owner's permissions of the old file, and none for group and others. On
// Windows both take the access list that their folder passes down: whoever may
// read the folder's files may read them, even if the old file had a stricter
// list of its own.
func Apply(ctx context.Context, path string, original, out []byte, now time.Time) (string, error) {
	current, err := ReadWhenFree(ctx, path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if len(original) != 0 {
			return "", fmt.Errorf("%s: %w", path, ErrChangedSincePlan)
		}
		place := realPath(path)
		recheck := func() error {
			if realPath(path) != place {
				return fmt.Errorf("%s: %w", path, ErrChangedSincePlan)
			}
			return unchanged(path, nil)
		}
		if err := writeAtomically(ctx, path, out, newFileMode, now, recheck); err != nil {
			return "", err
		}
		pruneBackups(path, "")
		return "", nil
	case err != nil:
		return "", err
	case !bytes.Equal(current, original):
		return "", fmt.Errorf("%s: %w", path, ErrChangedSincePlan)
	}

	place, _ := finalPath(path)
	target, err := linkTarget(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(target)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	mode := privateMode(info.Mode().Perm())
	backup, err := writeBackup(ctx, path, current, mode, now)
	if err != nil {
		return "", err
	}
	recheck := func() error {
		// Where path leads to another file by now, that one can hold the same.
		// Where the system cannot say, what the file holds has to do. The read
		// comes last: whatever is saved between it and the rename is lost.
		if now, err := finalPath(path); err == nil && now != place {
			return fmt.Errorf("%s: %w", path, ErrChangedSincePlan)
		}
		return unchanged(path, current)
	}
	if err := writeAtomically(ctx, target, out, mode, now, recheck); err != nil {
		return withoutBackup(ctx, err, backup, recheck)
	}
	pruneBackups(path, backup.path)
	return backup.path, nil
}

// withoutBackup ends an edit that failed for err, and returns what Apply does.
// While recheck finds the file as it was, backup would only be clutter that
// may hold a secret, so it goes. Otherwise it may be the only copy of what the
// file held, so it stays. A backup that somebody else has removed needs no
// word.
func withoutBackup(ctx context.Context, err error, backup madeFile, recheck func() error) (string, error) {
	same := false
	removed := cleanUp(ctx, func() error {
		err := recheck()
		if same = err == nil; !same {
			return err
		}
		return backup.remove()
	})
	path := backup.where()
	switch {
	case removed == nil || path == "":
		return "", err
	case same:
		return path, leaving(err, needlessBackup(path))
	default:
		return path, leaving(err, "what it held before is kept in "+path)
	}
}

// needlessBackup says that the backup at path stays beside a file that still
// holds the same.
func needlessBackup(path string) string {
	return fmt.Sprintf("its backup %s could not be removed; the file is as it was, so you can delete the backup", path)
}

// linkTarget returns where the file that path opens really is, at the end of
// every link on the way, which is the path to replace it by. An answer counts
// only if it leads to that file. The one of filepath.EvalSymlinks comes first,
// as Apply has always resolved paths that way, and then the system's. On Windows
// EvalSymlinks fails at a junction on the way, such as one that moves a home or
// config folder to another drive. It also looks at each folder on the way by
// itself, and Windows drops a blank at the end of a path, so it takes a folder
// called "work " for one called "work" beside it.
//
// The system has no answer for some paths, such as one that names a volume
// without a drive letter by its GUID name. If EvalSymlinks fails there too, the
// system's error is the one returned: it says why, and it names path.
func linkTarget(path string) (string, error) {
	target, walkErr := filepath.EvalSymlinks(path)
	if walkErr == nil && sameFile(target, path) {
		return target, nil
	}
	place, err := finalPath(path)
	switch {
	case err != nil && walkErr != nil:
		return "", err
	case err != nil:
		// A message around two errors is its own root cause, so a caller that
		// prints only that gives this reason too.
		reason := errors.New("its real path cannot be found, so nothing was written to it")
		return "", fmt.Errorf("%s: %w", path, fmt.Errorf("%w: %w", reason, rootcause.Of(err)))
	case !sameFile(place, path):
		return "", fmt.Errorf("%s: %w", path,
			fmt.Errorf("the system gives %s as its path, which does not lead to it, so nothing was written to it", place))
	default:
		return place, nil
	}
}

// sameFile reports whether a and b lead to one file under one name. Two hard
// links are one file with one ID, and a rename replaces only the name it is
// given, so the ID has to do only where the system cannot place them.
func sameFile(a, b string) bool {
	placeA, errA := finalPath(a)
	placeB, errB := finalPath(b)
	if errA == nil && errB == nil {
		return placeA == placeB
	}
	entryA, errA := fspath.Follow(a)
	entryB, errB := fspath.Follow(b)
	return errA == nil && errB == nil && entryA.ID == entryB.ID
}

// folderOf returns the folder that holds the file at path. It ends in a
// separator, without which Windows would drop a blank at the end of its name.
func folderOf(path string) string {
	return filepath.Dir(path) + string(filepath.Separator)
}

// realPath returns path without the links above it, or path itself where the
// system cannot say where they lead. It asks the system rather than
// filepath.EvalSymlinks, which leaves a junction as it is when nothing follows
// it in the path.
func realPath(path string) string {
	dir, err := finalPath(folderOf(path))
	if err != nil {
		return path
	}
	return filepath.Join(dir, filepath.Base(path))
}

// privateMode is mode without any permission for group or others.
func privateMode(mode fs.FileMode) fs.FileMode {
	return mode &^ 0o077
}

// unchanged reads the file at path once more and returns ErrChangedSincePlan
// unless it still holds original, or is still missing when original is nil.
func unchanged(path string, original []byte) error {
	current, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		if original == nil {
			return nil
		}
		return fmt.Errorf("%s: %w", path, ErrChangedSincePlan)
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	if original == nil || !bytes.Equal(current, original) {
		return fmt.Errorf("%s: %w", path, ErrChangedSincePlan)
	}
	return nil
}

// writeBackup writes data, which the file at path holds, to a new file beside
// it.
func writeBackup(ctx context.Context, path string, data []byte, mode fs.FileMode, now time.Time) (madeFile, error) {
	for n := 1; n <= maxBackupsPerSecond; n++ {
		name := backupName(path, backupStamp{at: now, n: n})
		file, err := os.OpenFile(filepath.Clean(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return madeFile{}, fmt.Errorf("create backup of %s: %w", path, err)
		}
		backup, err := finish(file, name, data, mode)
		if err != nil {
			err = fmt.Errorf("write backup %s: %w", name, err)
			if cleanUp(ctx, backup.remove) != nil {
				err = leaving(err, needlessBackup(name))
			}
			return madeFile{}, err
		}
		return backup, nil
	}
	return madeFile{}, fmt.Errorf("create backup of %s: %d backups from this second already exist", path, maxBackupsPerSecond)
}

// pruneBackups removes, as well as it can, all but keptBackups of the
// backups writeBackup made of the file at path: made, the one just made,
// which is "" when there is none, and the newest of the others. Their names
// say how new they are, and a clock that was set back can leave older ones
// that look newer than made. It knows them by the names writeBackup gives
// them (IsBackup), so it never removes a file of any other name.
func pruneBackups(path, made string) {
	dir, base := folderOf(path), filepath.Base(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	keep := keptBackups
	type backup struct {
		name string
		backupStamp
	}
	var backups []backup
	for _, entry := range entries {
		stamp, ok := parseBackupName(base, entry.Name())
		if !ok || !entry.Type().IsRegular() {
			continue
		}
		if made != "" && entry.Name() == filepath.Base(made) {
			keep--
			continue
		}
		backups = append(backups, backup{entry.Name(), stamp})
	}
	slices.SortFunc(backups, func(a, b backup) int {
		return cmp.Or(b.at.Compare(a.at), cmp.Compare(b.n, a.n))
	})
	for _, b := range backups[min(keep, len(backups)):] {
		_ = os.Remove(filepath.Join(dir, b.name))
	}
}

// writeAtomically replaces the file at path with data by renaming a
// temporary file over it, once recheck finds nothing changed.
func writeAtomically(ctx context.Context, path string, data []byte, mode fs.FileMode, now time.Time, recheck func() error) error {
	dir, base := filepath.Dir(path), filepath.Base(path)
	removeLeftovers(folderOf(path), base, now)
	temp, err := os.CreateTemp(dir, tempPrefix(base)+"*"+tempSuffix)
	if err != nil {
		return fmt.Errorf("create a temporary file beside %s: %w", path, err)
	}
	made, err := finish(temp, temp.Name(), data, mode)
	if err != nil {
		err = fmt.Errorf("write %s: %w", made.path, err)
	} else {
		err = replace(ctx, made.path, path, recheck)
	}
	if err == nil || cleanUp(ctx, made.remove) == nil {
		return err
	}
	if left := made.where(); left != "" {
		err = leaving(err, fmt.Sprintf("the text that was to replace it is still in %s, which could not be removed; delete that file, as it may hold a secret", left))
	}
	return err
}

// removeLeftovers removes, as well as it can, the temporary files in dir that
// were written for the file called base (IsTemporary) and are leftoverAge old
// or older.
func removeLeftovers(dir, base string, now time.Time) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !IsTemporary(base, entry.Name()) {
			continue
		}
		if info, err := entry.Info(); err == nil && now.Sub(info.ModTime()) >= leftoverAge {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// finish writes data to file, which Apply has just made at path, gives it
// mode, flushes it to disk and closes it. It returns what it wrote to also
// when that failed.
func finish(file *os.File, path string, data []byte, mode fs.FileMode) (madeFile, error) {
	info, err := file.Stat()
	if err == nil {
		_, err = file.Write(data)
	}
	if err == nil {
		err = file.Chmod(mode)
	}
	if err == nil {
		err = file.Sync()
	}
	return madeFile{path: path, real: realPath(path), info: info}, cmp.Or(err, file.Close())
}
