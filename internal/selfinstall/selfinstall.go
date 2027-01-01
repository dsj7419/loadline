// Package selfinstall puts the running loadline where the hooks run it.
package selfinstall

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/fsperm"
)

// executableMode lets only the user run, read and replace the installed
// binary.
const executableMode fs.FileMode = 0o700

// Path returns where Install puts the binary, <dataDir>/bin/loadline
// (loadline.exe on Windows), with forward slashes as settings need. It creates
// nothing.
func Path(dataDir string) string {
	return filepath.ToSlash(installTarget(dataDir))
}

func installTarget(dataDir string) string {
	name := "loadline"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dataDir, "bin", name)
}

// Install copies the binary at src, normally the running one, to Path(dataDir),
// which settings refer to, so hooks keep working wherever the downloaded copy
// goes. It does nothing when the installed copy is already identical, and
// returns Path(dataDir). Otherwise it first makes the bin directory private to
// the user, and refuses one that is a link, which the copy would follow.
//
// The copy is written to a temporary file and renamed over the target. Unix
// replaces an executable that is running, so a rename it refuses is an error.
// Windows will not replace an executable that is running, as the installed
// one is whenever a hook or the server is, but it will rename one, so then
// the running binary is moved aside to loadline.exe.old, replacing any older
// one, or to the first free loadline.exe.old-<n> when the older one is still
// running too, and the rename is tried again. RemoveAside removes what was
// moved aside once nothing runs it.
func Install(src, dataDir string) (string, error) {
	target := installTarget(dataDir)
	pending, err := Plan(src, dataDir)
	if err != nil {
		return "", err
	}
	if pending == Nothing {
		return filepath.ToSlash(target), nil
	}

	bin := filepath.Dir(target)
	if err := datadir.CheckLink(bin); err != nil {
		return "", err
	}
	if err := fsperm.MkdirAll(bin); err != nil {
		return "", err
	}
	// Every hook runs the binary here, so only the user may replace it,
	// whatever the folder above passes down. Made private before the copy is
	// written, bin never lets anyone else at the new binary, even for a
	// moment, and the binaries already in it lose what they inherited.
	if err := fsperm.Private(bin); err != nil {
		return "", err
	}
	temp, err := copyToTemp(src, bin)
	if err != nil {
		return "", err
	}
	if err := replaceFile(temp, target); err != nil {
		_ = os.Remove(temp)
		return "", err
	}
	return filepath.ToSlash(target), nil
}

// Pending is what is left for Install to do.
type Pending int

const (
	// Nothing means that the installed binary is identical already.
	Nothing Pending = iota
	// Add means that no binary is installed.
	Add
	// Replace means that the installed binary is another one, or that the
	// user cannot run or may not read it.
	Replace
)

// Plan reports what Install would do with src, writing nothing. An installed
// binary that the user may not read is replaced: that takes rights on its folder
// alone.
func Plan(src, dataDir string) (Pending, error) {
	pending, err := compare(src, dataDir)
	if pending == Replace {
		return Replace, nil
	}
	return pending, err
}

// compare tells what puts src in dataDir, and fails where it cannot tell whether
// that is installed already: with Replace for a binary that the user may not
// read, whatever securing dataDir does, and otherwise with Nothing.
func compare(src, dataDir string) (Pending, error) {
	target := installTarget(dataDir)
	srcInfo, err := os.Stat(src)
	if err != nil {
		return Nothing, fmt.Errorf("read %s: %w", src, err)
	}
	targetInfo, err := os.Stat(target)
	if errors.Is(err, fs.ErrNotExist) {
		return Add, nil
	}
	if err != nil {
		return Nothing, fmt.Errorf("read %s: %w", target, err)
	}
	if srcInfo.Size() != targetInfo.Size() || !Executable(targetInfo.Mode()) {
		return Replace, nil
	}

	srcSum, err := fileDigest(src)
	if err != nil {
		return Nothing, err
	}
	targetSum, err := fileDigest(target)
	switch {
	case errors.Is(err, fs.ErrPermission) && !SecureLetsCompare(dataDir, err):
		return Replace, err
	case err != nil || bytes.Equal(srcSum, targetSum):
		return Nothing, err
	}
	return Replace, nil
}

// Executable reports whether a file of this mode can be run by the user that
// owns it. Windows has no execute bit, so every file qualifies; on macOS and
// Linux the hooks and launchers run the binary as the user, so the owner
// execute bit must be set.
func Executable(mode fs.FileMode) bool {
	return runtime.GOOS == "windows" || mode.Perm()&0o100 != 0
}

func fileDigest(path string) ([]byte, error) {
	file, err := os.Open(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return digest.Sum(nil), nil
}

// copyToTemp copies src to a new executable file in dir and returns its path.
func copyToTemp(src, dir string) (string, error) {
	in, err := os.Open(filepath.Clean(src))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", src, err)
	}
	defer func() { _ = in.Close() }()

	out, err := os.CreateTemp(dir, ".loadline-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create a temporary file in %s: %w", dir, err)
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(executableMode)
	}
	if err == nil {
		err = out.Sync()
	}
	if err := errors.Join(err, out.Close()); err != nil {
		_ = os.Remove(out.Name())
		return "", fmt.Errorf("copy %s to %s: %w", src, dir, err)
	}
	return out.Name(), nil
}

// rename is os.Rename. Tests replace it to make a file look held by another
// process.
var rename = os.Rename

// renameBudget bounds how long replacing the binary waits out another
// process's brief hold on it: an antivirus scan of the new copy, or the
// loader of a hook that has just started from the old one.
var renameBudget = 2 * time.Second

// replaceFile renames temp over target. Windows (movesRunningBinaryAside)
// refuses to replace a running binary for as long as it runs, so target is
// moved aside without a wait, and temp takes its place. Elsewhere a refusal has
// a cause that moving target aside would not cure, so it is returned, and
// target stays where hooks run it.
func replaceFile(temp, target string) error {
	err := rename(temp, target)
	if err == nil {
		return nil
	}
	_, statErr := os.Stat(target)
	switch {
	case errors.Is(statErr, fs.ErrNotExist):
		// A first install. Nothing is at target, so a refusal can only be a
		// brief hold, such as a scan of the new copy.
		if err := renameRetrying(temp, target, time.Now().Add(renameBudget), filehold.Transient); err != nil {
			return fmt.Errorf("install %s: %w", target, err)
		}
		return nil
	case statErr != nil:
		return fmt.Errorf("install %s: %w", target, errors.Join(err, statErr))
	case !movesRunningBinaryAside:
		return fmt.Errorf("install %s: %w", target, err)
	}

	deadline := time.Now().Add(renameBudget)
	aside, asideErr := moveAside(target, deadline)
	if asideErr != nil {
		return fmt.Errorf("install %s: %w", target, errors.Join(err, asideErr))
	}
	// Nothing is at target now, so a refusal can only be a brief hold.
	if err := renameRetrying(temp, target, deadline, filehold.Transient); err != nil {
		// Put the previous binary back so the hooks that run it keep working.
		if rollbackErr := renameRetrying(aside, target, time.Now().Add(renameBudget), filehold.Transient); rollbackErr != nil {
			return fmt.Errorf("install %s: %w; the previous binary is left at %s, as putting it back failed: %w",
				target, err, aside, rollbackErr)
		}
		return fmt.Errorf("install %s: %w", target, err)
	}
	return nil
}

// maxAsideNames bounds the search for a free name to move a binary aside to.
const maxAsideNames = 100

// asideName returns the name moveAside tries n-th for target: target.old for
// n = 0, and target.old-<n> for n from 1 to maxAsideNames.
func asideName(target string, n int) string {
	if n == 0 {
		return target + ".old"
	}
	return target + ".old-" + strconv.Itoa(n)
}

// moveAside renames target to target.old, replacing an older one, and when
// that older one is running too, to the first name target.old-<n> not yet
// taken. It returns the new name. It waits until deadline for another
// process to let go of target.
func moveAside(target string, deadline time.Time) (string, error) {
	aside := asideName(target, 0)
	// Windows answers access denied for as long as the older .old runs. A
	// sharing violation comes from a hold on target, which is worth waiting
	// out.
	err := renameRetrying(target, aside, deadline, filehold.IsSharingViolation)
	if err == nil {
		return aside, nil
	}
	for n := 1; n <= maxAsideNames; n++ {
		candidate := asideName(target, n)
		if _, statErr := os.Lstat(candidate); !errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		// Nothing holds a name that does not exist yet, so any refusal here
		// is a brief hold on target.
		if renameErr := renameRetrying(target, candidate, deadline, filehold.Transient); renameErr != nil {
			return "", errors.Join(err, renameErr)
		}
		return candidate, nil
	}
	return "", fmt.Errorf("%w; %s to -%d are taken too", err, asideName(target, 1), maxAsideNames)
}

// renameRetrying renames from to to, waiting until deadline for a hold to
// pass. retryable tells which errors come from one.
func renameRetrying(from, to string, deadline time.Time, retryable func(error) bool) error {
	return filehold.WaitOut(deadline, retryable, func() error { return rename(from, to) })
}

// Aside returns the binaries that upgrades moved aside in the bin
// folder of dataDir, in the order moveAside names them: each regular file
// named as moveAside names one. It looks on every system, since earlier
// versions could move one aside on any. It changes nothing. It refuses a bin
// folder that is a link, since what it leads to is not Loadline's.
func Aside(dataDir string) ([]string, error) {
	target := installTarget(dataDir)
	if err := datadir.CheckLink(filepath.Dir(target)); err != nil {
		return nil, err
	}
	var found []string
	for n := range maxAsideNames + 1 {
		path := asideName(target, n)
		info, err := os.Lstat(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			// The names share one folder, so the rest would fail alike.
			return found, fmt.Errorf("read %s: %w", path, err)
		case info.Mode().IsRegular():
			found = append(found, path)
		}
	}
	return found, nil
}

// remove is os.Remove. Tests replace it to make a removal fail.
var remove = os.Remove

// RemoveAside removes the binaries Aside finds, and returns those it
// removed. Windows refuses to delete a binary while it runs, as an old
// server or hook may for long after the upgrade, so one held is left for a
// later run without a word. Any other failure is returned, once the rest
// are removed, for the caller to report: this is housekeeping, which never
// makes an install or a server fail.
//
// It also removes the copies that killed installs left behind, which nothing
// ever ran, and says nothing of them.
func RemoveAside(dataDir string) ([]string, error) {
	found, err := Aside(dataDir)
	if err == nil {
		removeCopiesLeftBehind(filepath.Dir(installTarget(dataDir)))
	}
	failures := []error{err}
	var removed []string
	for _, path := range found {
		err := remove(path)
		switch {
		case err == nil:
			removed = append(removed, path)
		case filehold.Transient(err), errors.Is(err, fs.ErrNotExist):
			// Held, or gone already: an install and a server that start
			// together both remove these, and one finds the other was first.
		default:
			failures = append(failures, fmt.Errorf("remove %s: %w", path, err))
		}
	}
	return removed, errors.Join(failures...)
}

// removeCopiesLeftBehind removes the files that an install killed while it
// copied the program (copyToTemp) left in bin, as far as it can: one it cannot
// remove is left to the next run.
func removeCopiesLeftBehind(bin string) {
	entries, _ := os.ReadDir(bin)
	for _, entry := range entries {
		if datadir.LeftBehind(entry) {
			_ = os.Remove(filepath.Join(bin, entry.Name()))
		}
	}
}
