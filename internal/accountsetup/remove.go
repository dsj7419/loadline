package accountsetup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/pathkey"
	"github.com/dsj7419/loadline/internal/rootcause"
)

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
// with the main account's any more, and changes nothing. That is only what Plan
// sets up: the links, the name of the shared history in the account's folder,
// and the launchers. The folder itself and everything else in it stay.
//
// A run of Apply that stopped can have left a name of the history or a launcher
// under a temporary name. Those go too.
//
// A folder that is not the account's own is refused, as nothing in it is the
// account's either.
func PlanRemoval(l Layout, fsys FS) (Removal, error) {
	r := remover{Layout: l, fsys: fsys}
	if err := r.plan(); err != nil {
		return Removal{}, err
	}
	return r.removal, nil
}

type remover struct {
	Layout
	fsys    FS
	removal Removal
	// ways are those from every link of the main account, once one is asked for.
	ways []way
}

func (r *remover) step(s Step) { r.removal.Steps = append(r.removal.Steps, s) }

func (r *remover) warn(format string, args ...any) {
	r.removal.Warnings = append(r.removal.Warnings, fmt.Sprintf(format, args...))
}

func (r *remover) conflict(path, format string, args ...any) {
	r.removal.Conflicts = append(r.removal.Conflicts, Conflict{Path: path, Problem: fmt.Sprintf(format, args...)})
}

func (r *remover) plan() error {
	found, err := r.folder()
	if err != nil {
		return err
	}
	if found {
		for _, name := range SharedDirs {
			if err := r.sharedDir(name); err != nil {
				return err
			}
		}
		if err := r.history(); err != nil {
			return err
		}
		r.days()
	}
	r.launchers()
	return nil
}

// folder reports whether the account has a folder.
func (r *remover) folder() (bool, error) {
	if _, found, err := look(r.fsys, r.Folder); err != nil || !found {
		return false, err
	}
	if err := checkOwnFolder(r.fsys, r.Folder, r.Main); err != nil {
		return false, fmt.Errorf("%w. Nothing was changed", err)
	}
	return true, nil
}

// checkOwnFolder fails unless folder is an ordinary folder, and not main, that of
// the main account. In any other one the links can be those of somebody else.
func checkOwnFolder(fsys FS, folder, main string) error {
	entry, err := fsys.Inspect(folder)
	switch {
	case err != nil:
		return err
	case leadToOne(fsys, folder, main):
		return fmt.Errorf("%s leads to %s, the main account's folder", folder, main)
	case entry.Link:
		return fmt.Errorf("%s is a link, and what it leads to can be another account's: the account's folder itself belongs there", folder)
	case !entry.Folder:
		return fmt.Errorf("%s is not a folder", folder)
	}
	return nil
}

// takeOut plans to remove the link path, which is entry and leads to target in
// the main account's folder. A link that the main account itself goes through
// stays: without it, that account would lose what is behind it.
func (r *remover) takeOut(path, target string, entry fspath.Entry) error {
	if r.ways == nil {
		// What is in a folder that cannot be listed is passed over here. Ties
		// says in the end that it cannot tell.
		links, _ := linksIn(r.fsys, r.Main)
		var err error
		if r.ways, err = waysFrom(r.fsys, links); err != nil {
			return fmt.Errorf("%w. Nothing was changed", err)
		}
	}
	if w, needed := onTheWay(r.ways, entry.ID); needed {
		r.conflict(path, "%s, and re-run.", w.needs())
		return nil
	}
	r.step(Step{Op: RemoveLink, Path: path, Target: target})
	return nil
}

// needs says of a link that the main account goes through what to do about it.
func (w way) needs() string {
	return fmt.Sprintf("is on the way from %s to %s, so the main account would lose that, and Loadline leaves the link. "+
		"Let %s lead to %s itself", w.from, w.to, w.from, w.to)
}

// sharedDir plans to take out the link to one of the SharedDirs.
func (r *remover) sharedDir(name string) error {
	main, account := filepath.Join(r.Main, name), filepath.Join(r.Folder, name)
	entry, found, err := look(r.fsys, account)
	const leaves = ", so Loadline leaves it. " + movedByHand
	switch {
	case err != nil || !found:
		return err
	case entry.Link && leadsTo(r.fsys, account, main):
		return r.takeOut(account, main, entry)
	case entry.Link:
		if _, err := r.fsys.Follow(account); err != nil && !errors.Is(err, fs.ErrNotExist) {
			r.conflict(account, "is a link that cannot be followed to %s (%v)"+leaves, main, err)
			return nil
		}
		r.conflict(account, "is a link that does not lead to %s"+leaves, main)
	case !entry.Folder:
		r.conflict(account, "is a file, and not a link to %s"+leaves, main)
	case leadToOne(r.fsys, account, main):
		r.conflict(account, "is the folder that %s leads to, so files of the main account are in it, and Loadline leaves both. "+
			"To take the account apart from the main one, put this folder in the place of that link, and re-run.", main)
	default:
		names, err := r.fsys.Names(account)
		if err != nil {
			return err
		}
		if len(names) == 0 {
			r.warn("%s is an empty folder and no link. Loadline leaves it.", account)
			return nil
		}
		r.conflict(account, "is a folder that holds %s, and not a link to %s"+leaves, slices.Min(names), main)
	}
	return nil
}

// leadsTo reports whether the link path leads to main, or holds main's path: main
// can be on a drive that is not there. A link that cannot be followed for another
// reason may lead elsewhere.
func leadsTo(fsys FS, path, main string) bool {
	if _, err := fsys.Follow(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	if shares(fsys, path, main) {
		return true
	}
	target, err := fsys.Target(path)
	return err == nil && pathkey.Key(target) == pathkey.Key(main)
}

// history plans to take the shared history out of the account's folder. One that
// is not the shared one is the account's own, and stays.
func (r *remover) history() error {
	main, account := filepath.Join(r.Main, historyFile), filepath.Join(r.Folder, historyFile)
	entry, found, err := look(r.fsys, account)
	if err != nil {
		return err
	}
	if found && entry.Link {
		if leadsTo(r.fsys, account, main) {
			if err := r.takeOut(account, main, entry); err != nil {
				return err
			}
		}
		found = false
	}
	var names []string
	if found {
		names = append(names, account)
	}
	left, err := r.fsys.Names(r.Folder)
	if err != nil {
		return err
	}
	slices.Sort(left)
	for _, name := range left {
		if strings.HasPrefix(name, backupPrefix) || strings.HasPrefix(name, "."+historyFile) && isTemporary(name) {
			names = append(names, filepath.Join(r.Folder, name))
		}
	}
	if _, found, err := look(r.fsys, main); err != nil || !found {
		return err
	}
	for _, name := range names {
		same, err := r.fsys.SameFile(name, main)
		if err != nil {
			return err
		}
		if same {
			r.step(Step{Op: RemoveName, Path: name, Shared: main})
		}
	}
	return nil
}

// days tells of a number of days in the account's own settings that is shorter than
// the usual one. Plan can have put it there, for the transcripts that were shared.
func (r *remover) days() {
	own := filepath.Join(r.Folder, settingsFile)
	says, problem, err := readRetention(r.fsys, own)
	if err != nil || problem != "" || !says.isShorter(retention{days: daysOf(usualDays)}) {
		return
	}
	r.removal.Notes = append(r.removal.Notes, fmt.Sprintf("%s %s, and that stays: Claude Code deletes the account's own transcripts after %s days, "+
		"which would be %s without it. Change it there to keep them longer.", own, says, says.raw, usualDays))
}

// launchers plans to remove the account's launchers. Whatever else has the name
// of one is the user's, and stays, and so does one with a comment of the user's.
func (r *remover) launchers() {
	launchers := Launchers(r.Layout)
	if len(launchers) == 0 {
		return
	}
	// Without a listing only leftovers are missed, and no run needs them gone.
	left, _ := r.fsys.Names(r.Bin)
	slices.Sort(left)
	for _, launcher := range launchers {
		_, found, err := look(r.fsys, launcher.Path)
		same := false
		if err == nil && found {
			same, err = isLauncher(r.fsys, launcher.Path, launcher, hasNoOtherComment)
		}
		switch {
		case err != nil:
			r.warn("%s cannot be read (%v); leaving it alone", launcher.Path, err)
		case same:
			r.step(launcher.removal(launcher.Path))
		case found:
			r.warn("%s is not as Loadline writes it; leaving it alone", launcher.Path)
		}
		for _, name := range left {
			path := filepath.Join(r.Bin, name)
			if !strings.HasPrefix(name, temporaryPrefix(launcher.Path)) || !isTemporary(name) {
				continue
			}
			if same, err := isLauncher(r.fsys, path, launcher, hasNoOtherComment); err == nil && same {
				r.step(launcher.removal(path))
			}
		}
	}
}

func (l Launcher) removal(path string) Step {
	return Step{Op: RemoveFile, Path: path, Content: l.Content, Kind: l.Kind}
}

// isLauncher reports whether path, which exists, is an ordinary file that isSame
// takes for launcher.
func isLauncher(fsys FS, path string, launcher Launcher, isSame func(kind LauncherKind, existing, want []byte) bool) (bool, error) {
	entry, err := fsys.Inspect(path)
	if err != nil || entry.Link || entry.Folder {
		return false, err
	}
	content, err := fsys.ReadFile(path)
	return err == nil && isSame(launcher.Kind, content, launcher.Content), err
}

// detachLink removes the link step.Path if it still leads to step.Target, and no
// link directly in the main account's folder goes through it by now. Those deeper
// in there were looked at when the step was planned: to look at all of them again
// before each step would take too long.
func detachLink(step Step) error {
	main := filepath.Dir(step.Target)
	if err := checkOwnFolder(OSFS{}, filepath.Dir(step.Path), main); err != nil {
		return err
	}
	entry, err := fspath.Inspect(step.Path)
	if err != nil {
		return err
	}
	if !entry.Link || !leadsTo(OSFS{}, step.Path, step.Target) {
		return fmt.Errorf("%s is not the link to %s any more that it was, and stays", step.Path, step.Target)
	}
	_, links, err := OSFS{}.List(main)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for i, name := range links {
		links[i] = filepath.Join(main, name)
	}
	ways, err := waysFrom(OSFS{}, links)
	if err != nil {
		return err
	}
	if w, needed := onTheWay(ways, entry.ID); needed {
		return fmt.Errorf("%s %s", step.Path, w.needs())
	}
	return fslink.RemoveLink(step.Path)
}

// detachHistory takes the name step.Path from the file that step.Shared is a name
// of. The file itself stays, under that name.
func detachHistory(step Step) error {
	if err := checkOwnFolder(OSFS{}, filepath.Dir(step.Path), filepath.Dir(step.Shared)); err != nil {
		return err
	}
	aside, err := setAside(step.Path, func(name string) error {
		same, err := fslink.SameFile(name, step.Shared)
		if err != nil {
			return fmt.Errorf("compare %s with the shared history: %w", step.Path, err)
		}
		if !same {
			return fmt.Errorf("%s is not the shared history %s any more", step.Path, step.Shared)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := removeName(aside); err != nil {
		return fmt.Errorf("%s has the name %s now, and keeps it: %w", step.Path, aside, err)
	}
	return nil
}

// removeLauncher removes the launcher step.Path if it still runs the lines of
// step.Content and has no comment of the user's. Of a file with several names it
// takes that one alone, as os.Remove would change what the names have in common.
func removeLauncher(step Step) error {
	aside, err := setAside(step.Path, func(name string) error {
		same, err := isLauncher(OSFS{}, name, Launcher{Kind: step.Kind, Content: step.Content}, hasNoOtherComment)
		if err != nil {
			return fmt.Errorf("look at %s: %w", step.Path, rootcause.Of(err))
		}
		if !same {
			return fmt.Errorf("%s is not Loadline's launcher any more", step.Path)
		}
		return nil
	})
	if err != nil {
		return err
	}
	remove := os.Remove
	if entry, err := fspath.Inspect(aside); err == nil && entry.Names > 1 {
		remove = removeName
	}
	if err := remove(aside); err != nil {
		return fmt.Errorf("%s has the name %s now, which cannot be removed: %w", step.Path, aside, rootcause.Of(err))
	}
	return nil
}

// setAside gives the file path a temporary name, which it returns, for a caller
// that is about to remove it. Another program can put a file of its own at path
// at any moment, and most systems remove by name alone. So check looks at the
// file before, and once more under the name that no other program knows. A file
// that fails there keeps that name, and the error says it. path can be such a
// temporary name already, which a run that stopped here left.
func setAside(path string, check func(name string) error) (string, error) {
	if err := check(path); err != nil {
		return "", err
	}
	if isTemporary(filepath.Base(path)) {
		return path, nil
	}
	aside := temporaryBeside(path)
	if err := rename(path, aside); err != nil {
		return "", fmt.Errorf("%s stays as it is: %w", path, rootcause.Of(err))
	}
	if err := check(aside); err != nil {
		return "", fmt.Errorf("another program has put a file at %s, and that is in %s now: %w", path, aside, err)
	}
	return aside, nil
}

var temporaryName = regexp.MustCompile(`^\..+\.loadline-[A-Z2-7]+\.tmp$`)

// isTemporary reports whether name is one that temporaryBeside gives.
func isTemporary(name string) bool { return temporaryName.MatchString(name) }

// HasLaunchers reports whether the account in l has all of its launchers.
func HasLaunchers(l Layout, fsys FS) bool {
	launchers := Launchers(l)
	return len(launchers) > 0 && !slices.ContainsFunc(launchers, func(launcher Launcher) bool {
		same, err := isLauncher(fsys, launcher.Path, launcher, SameLauncher)
		return err != nil || !same
	})
}
