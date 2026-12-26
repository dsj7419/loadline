package accountsetup

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fsperm"
)

// linkDir, hardLink, removeName, rename and openNew are what a step calls. Tests
// replace them: not every file system at hand refuses a link or runs out of room,
// and what happens between two calls of a program happens too seldom.
var (
	linkDir    = fslink.LinkDir
	hardLink   = fslink.HardLink
	removeName = fslink.RemoveName
	rename     = os.Rename
	openNew    = func(path string, mode fs.FileMode) (newFile, error) {
		return os.OpenFile(filepath.Clean(path), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	}
)

// newFile is a file that openNew made.
type newFile interface {
	io.WriteCloser
	Stat() (fs.FileInfo, error)
	Sync() error
}

// ErrInterrupted is Apply's answer when its context ended while steps were left.
var ErrInterrupted = errors.New("interrupted")

// Applied is what Apply did.
type Applied struct {
	// Steps are the steps done, with the names they really gave.
	Steps []Step
	// Warnings say what could not be shared.
	Warnings []string
}

// Apply takes the steps that Plan or PlanRemoval gave, in order. Things can have
// changed since they looked, so each step looks again right before it acts, and
// Apply stops at the first that meets something else than they did. The error
// names the path, and what was done until then stays, except an account's folder
// that is still empty. Planning and applying again goes on from there.
//
// Once ctx has ended, Apply begins no further step and returns ErrInterrupted. A
// step that waits for another program to let go of the settings ends then, too,
// with jsonedit.ErrInterrupted.
//
// No step of Plan notices a link that has taken the place of the account's folder
// itself since then, but only a program of the same user can put one there. The
// steps of PlanRemoval do, as they would take out the links of another account.
//
// Where the file system has no hard links the history stays as it is, with a
// warning, and the other steps are still taken.
func Apply(ctx context.Context, steps []Step) (Applied, error) {
	var applied Applied
	unshared := map[string]bool{}
	for _, step := range steps {
		if unshared[step.Path] {
			continue
		}
		done, err := take(ctx, step)
		if errors.Is(err, fslink.ErrHardLinkUnsupported) {
			unshared[step.Path] = true
			applied.Warnings = append(applied.Warnings,
				filepath.Base(step.Path)+" is not shared: it cannot be hard-linked. The file system has no hard links, "+
					"the two folders are on two volumes, or the system does not allow it.")
			continue
		}
		if err != nil {
			applied.takeBackEmpty(steps)
			return applied, err
		}
		applied.Steps = append(applied.Steps, done)
	}
	return applied, nil
}

// takeBackEmpty removes the folder that this run made for other steps to put
// something in, the account's, when nothing is in it. A folder made in the main
// account's stays: a link can lead to it.
func (a *Applied) takeBackEmpty(steps []Step) {
	var kept []Step
	for _, made := range a.Steps {
		inIt := func(step Step) bool { return filepath.Dir(step.Path) == made.Path }
		if made.Op == MakeDir && slices.ContainsFunc(steps, inIt) && removeEmptyDir(made.Path) == nil {
			continue
		}
		kept = append(kept, made)
	}
	a.Steps = kept
}

// take does what step says, unless ctx has ended, and returns it with the name
// that was really given.
func take(ctx context.Context, step Step) (Step, error) {
	if ctx.Err() != nil {
		return step, ErrInterrupted
	}
	switch step.Op {
	case MakeDir:
		return step, os.Mkdir(step.Path, step.Mode)
	case LinkDir:
		if err := checkRetention(step); err != nil {
			return step, err
		}
		err := linkDir(step.Path, step.Target)
		if errors.Is(err, fslink.ErrNetworkTarget) {
			err = fmt.Errorf("the account's folder %s needs a home directory on a drive of this computer, and nothing that it shares can be elsewhere: %w",
				filepath.Dir(step.Path), err)
		}
		return step, err
	case RemoveEmptyDir:
		return step, removeEmptyDir(step.Path)
	case HardLink:
		return step, hardLink(step.Path, step.Target)
	case MoveAside:
		return moveAside(step)
	case WriteNew:
		return step, writeNew(step)
	case KeepDays:
		return keepDays(ctx, step)
	case RemoveLink:
		return step, detachLink(step)
	case RemoveName:
		return step, detachHistory(step)
	case RemoveFile:
		return step, removeLauncher(step)
	case CopyMCP:
		return step, fmt.Errorf("MCP server %s is copied by CopyMCPServers, not by Apply", step.Path)
	}
	return step, fmt.Errorf("%s: %s", step.Path, step)
}

// removeEmptyDir removes the folder path and nothing else: the system refuses
// one that holds anything, and a file. A link to a folder can take the
// folder's name after the look at it. Windows then removes the link, and never
// what it leads to; other systems refuse.
func removeEmptyDir(path string) error {
	entry, err := fsperm.Inspect(path)
	if err != nil {
		return err
	}
	if entry.Link || !entry.Folder {
		return fmt.Errorf("%s is not the empty folder any more that it was", path)
	}
	if err := rmdir(path); err != nil {
		return fmt.Errorf("remove the empty folder %s: %w", path, err)
	}
	return nil
}

// moveAside gives the file step.Path the name step.Target in place of its own,
// with something random at the end, so that no file can have that name. This is
// one rename. Nothing is written over, given back or removed, and the file has
// one name at every moment, the old one or the new one.
//
// Claude Code can be running, and can put a new file there at any moment:
//   - Before the rename, that file is the one that gets the new name.
//   - After it, the name is taken when the link to step.Shared comes to be made.
//     That is refused then, and the next run moves this file aside as well.
//
// Either way every prompt is in one of the files. One case cannot be prevented:
// a program that read the history before the rename, and after the link was
// made writes it back whole into the file of that name, writes over the shared
// one.
//
// Nothing is moved unless step.Shared can take the place: the two folders can be
// on two volumes, and then the account would be left without its history.
func moveAside(step Step) (Step, error) {
	entry, err := fsperm.Inspect(step.Path)
	if err != nil {
		return step, err
	}
	if entry.Link || entry.Folder {
		return step, fmt.Errorf("%s is not the file any more that it was", step.Path)
	}
	shared, err := fslink.SameFile(step.Path, step.Shared)
	if err != nil {
		return step, err
	}
	if shared {
		return step, fmt.Errorf("%s has been linked to %s by now", step.Path, step.Shared)
	}
	if err := tryName(step.Path, step.Shared); err != nil {
		return step, err
	}
	step.Target = strings.TrimSuffix(step.Target, randomPart) + rand.Text()
	return step, rename(step.Path, step.Target)
}

// tryName fails where the file target cannot have a name beside path. It gives
// it one and takes that away again.
func tryName(path, target string) error {
	temporary := temporaryBeside(path)
	err := hardLink(temporary, target)
	if errors.Is(err, fslink.ErrHardLinkUnsupported) {
		return err
	}
	if err != nil {
		return fmt.Errorf("%s stays as it is, because %s cannot be linked there: %w", path, target, reason(err))
	}
	if err := removeName(temporary); err != nil {
		return fmt.Errorf("%s stays as it is, because a second name that Loadline gave %s, %s, cannot be removed again: %w",
			path, target, temporary, reason(err))
	}
	return nil
}

// writeNew makes the file step.Path. It writes the content under a temporary
// name beside it and links that into place, so that a run that stops never
// leaves half a file, which the next one would take for the user's. A file
// system without hard links gives no such way, and the file is written in its
// place.
func writeNew(step Step) error {
	temporary := temporaryBeside(step.Path)
	defer func() { _ = os.Remove(temporary) }()
	_, err := create(temporary, step.Content, step.Mode)
	if err == nil {
		err = hardLink(step.Path, temporary)
	}
	if errors.Is(err, fslink.ErrHardLinkUnsupported) {
		return writeInPlace(step)
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", step.Path, reason(err))
	}
	return nil
}

// writeInPlace makes the file step.Path, or leaves none where it cannot write
// all of it. Only a run that is stopped in between leaves half a file.
//
// An empty file is whole once it is there, whatever fails after that, and
// another program may be writing into it already. So it stays.
func writeInPlace(step Step) error {
	made, err := create(step.Path, step.Content, step.Mode)
	if err == nil {
		return nil
	}
	err = fmt.Errorf("write %s: %w", step.Path, reason(err))
	if made == nil || len(step.Content) == 0 {
		return err
	}
	if left := takeBack(step, made); left != nil {
		return fmt.Errorf("%w; %w", err, left)
	}
	return err
}

// takeBack removes the file step.Path if it is still made, the one that this
// run put there, and nobody else has written into it. Another program can do
// either at any moment. So the file gets another name, and is looked at once
// more under that before it is removed.
func takeBack(step Step, made fs.FileInfo) error {
	isOurs := func(name string) bool {
		now, err := os.Lstat(name)
		if err != nil || !os.SameFile(made, now) {
			return false
		}
		content, err := os.ReadFile(filepath.Clean(name))
		return err == nil && bytes.HasPrefix(step.Content, content)
	}
	if !isOurs(step.Path) {
		return nil
	}
	aside := step.Path + ".unfinished-" + rand.Text()
	if err := rename(step.Path, aside); err != nil {
		return fmt.Errorf("what was written of it stays there: %w", reason(err))
	}
	if !isOurs(aside) {
		return fmt.Errorf("another program has written there, and that is in %s", aside)
	}
	return os.Remove(aside)
}

// temporaryBeside returns a name beside path that no other file has.
func temporaryBeside(path string) string {
	return filepath.Join(filepath.Dir(path), temporaryPrefix(path)+rand.Text()+".tmp")
}

// temporaryPrefix is what the temporary names beside path begin with.
func temporaryPrefix(path string) string { return "." + filepath.Base(path) + ".loadline-" }

// create makes the file path, which must not exist, and writes content to it.
// made is that file, also where it could not be written. It is nil where there
// is none, or the system would not say which it is.
func create(path string, content []byte, mode fs.FileMode) (made fs.FileInfo, err error) {
	file, err := openNew(path, mode)
	if err != nil {
		return nil, err
	}
	made, err = file.Stat()
	if err == nil {
		_, err = file.Write(content)
	}
	if err == nil {
		err = file.Sync()
	}
	return made, cmp.Or(err, file.Close())
}

// reason is what the system itself answered, without the paths it was asked
// about: one of them can be a temporary name, which says nothing to anyone.
func reason(err error) error {
	var link *os.LinkError
	if errors.As(err, &link) {
		return link.Err
	}
	var path *fs.PathError
	if errors.As(err, &path) {
		return path.Err
	}
	for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(err) {
		err = inner
	}
	return err
}
