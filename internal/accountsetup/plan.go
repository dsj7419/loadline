package accountsetup

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/pathkey"
)

// Op is what a Step does.
type Op uint8

const (
	// MakeDir makes the folder Path.
	MakeDir Op = iota + 1
	// LinkDir makes Path a link to the folder Target.
	LinkDir
	// RemoveEmptyDir removes Path, an empty folder where a link belongs.
	RemoveEmptyDir
	// HardLink gives the file Target a second name, Path.
	HardLink
	// MoveAside gives the file Path the name Target in place of its own.
	MoveAside
	// WriteNew makes the file Path, which holds Content.
	WriteNew
	// CopyMCP gives the account the main account's MCP server that is called
	// Path. CopyMCPServers takes such a step, and Apply does not.
	CopyMCP
	// KeepDays sets how many days the settings file Path has Claude Code keep
	// transcripts, to the number that Content holds. A file that says more by
	// then stays as it is.
	KeepDays
	// RemoveLink removes the link Path, which leads to the folder or file Target.
	RemoveLink
	// RemoveName takes the name Path from the file that Shared is a name of.
	RemoveName
	// RemoveFile removes the launcher Path, which runs the lines of Content.
	RemoveFile
)

// Step is one change to the accounts' folders, or to that of the launchers. What
// it makes must not exist yet.
type Step struct {
	Op   Op
	Path string
	// Target is, for MoveAside, the new name. Plan ends it in a *, for which
	// Apply puts something random, as os.CreateTemp does. For KeepDays, Apply
	// puts the name here that it kept the file under as it was, if it changed
	// one.
	Target string
	// Shared is, for MoveAside, the file that Path must not be a name of: a
	// file that is shared already is not moved. For RemoveName it is the file
	// that Path must be a name of.
	Shared string
	// Content is what WriteNew writes.
	Content []byte
	// Was is, for KeepDays, the number that the file had before, or "" for none.
	Was string
	// Kind is, for RemoveFile, what runs the launcher.
	Kind LauncherKind
	// Mode is that of the folder or file a step makes.
	Mode fs.FileMode
	// places are those that the step was planned for.
	places places
}

// String says in one line what the step does, or did.
func (s Step) String() string {
	name := filepath.Base(s.Path)
	switch s.Op {
	case MakeDir:
		return "created  " + s.Path
	case LinkDir, HardLink:
		return "linked   " + name
	case RemoveEmptyDir:
		return "removed  " + name + " (an empty folder)"
	case MoveAside:
		return "moved    " + name + " to " + filepath.Base(s.Target)
	case WriteNew:
		if name == memoryFile {
			return "created  " + name + " (imports " + strings.TrimPrefix(memoryImport, "@") + ")"
		}
		return "created  " + s.Path
	case CopyMCP:
		return "mcp      " + s.Path
	case KeepDays:
		was := ""
		if s.Was != "" {
			was = " (was " + s.Was + ")"
		}
		return "set      " + daysKey + " to " + string(s.Content) + " in " + name + was
	case RemoveLink, RemoveName:
		return "unlinked " + name
	case RemoveFile:
		return "removed  " + s.Path
	}
	return fmt.Sprintf("unknown step %d", s.Op)
}

// Conflict is something that keeps the account's folder from being set up, and
// that only the user can move out of the way.
type Conflict struct {
	Path string
	// Problem says what is wrong with Path, and what to do about it.
	Problem string
}

// String is the whole sentence.
func (c Conflict) String() string { return c.Path + " " + c.Problem }

// Setup is what Plan found.
type Setup struct {
	// Steps are what is left to do, in order. There are none when there is a
	// conflict.
	Steps []Step
	// Warnings say what stays unshared, or is not as the user may expect.
	Warnings []string
	// Notes say what Loadline leaves out where nothing is wrong, and what the
	// user can do instead. A warning says that something may need a look.
	Notes []string
	// Conflicts are all that Plan found, not only the first.
	Conflicts []Conflict
	places    places
}

const (
	folderMode fs.FileMode = 0o700
	fileMode   fs.FileMode = 0o600

	// backupPrefix and backupStamp make the name that an account's own history
	// gets when the shared one takes its place.
	backupPrefix = historyFile + ".unlinked-"
	backupStamp  = "20060102-150405"
	// randomPart ends such a name in a plan. See Step.Target.
	randomPart = "*"

	// movedByHand ends what is said of something in the way. Whatever that
	// is, nothing is lost with it.
	movedByHand = "Move it aside and re-run."
)

var errNoMainAccount = errors.New("~/.claude does not exist; run claude once, then add accounts")

// Plan says what is left to do until the account's folder shares what it should
// with the main account's, and changes nothing. now is the time that a file
// moved aside is named by.
func Plan(l Layout, fsys FS, now time.Time) (Setup, error) {
	p := planner{Layout: l, fsys: fsys, now: now, setup: Setup{places: placesOf(l, fsys)}}
	if err := p.plan(); err != nil {
		return Setup{}, err
	}
	if len(p.setup.Conflicts) > 0 {
		p.setup.Steps = nil
	}
	return p.setup, nil
}

type planner struct {
	Layout
	fsys  FS
	now   time.Time
	setup Setup
}

func (p *planner) step(s Step) {
	s.places = p.setup.places
	p.setup.Steps = append(p.setup.Steps, s)
}

func (p *planner) warn(format string, args ...any) {
	p.setup.Warnings = append(p.setup.Warnings, fmt.Sprintf(format, args...))
}

func (p *planner) note(format string, args ...any) {
	p.setup.Notes = append(p.setup.Notes, fmt.Sprintf(format, args...))
}

func (p *planner) conflict(path, format string, args ...any) {
	p.setup.Conflicts = append(p.setup.Conflicts, Conflict{Path: path, Problem: fmt.Sprintf(format, args...)})
}

func (p *planner) plan() error {
	usable, err := p.folders()
	if err != nil || !usable {
		return err
	}
	// Before any link: a run can stop after any step.
	if err := p.retention(); err != nil {
		return err
	}
	for _, name := range SharedDirs {
		if err := p.sharedDir(name); err != nil {
			return err
		}
	}
	if err := p.history(); err != nil {
		return err
	}
	if err := p.memory(); err != nil {
		return err
	}
	p.launchers()
	return nil
}

// folders plans the account's folder itself. It reports false when one of the
// two folders cannot be used, and what is in them does not matter then.
func (p *planner) folders() (bool, error) {
	_, found, err := look(p.fsys, p.Main)
	if err != nil {
		return false, err
	}
	if !found {
		return false, errNoMainAccount
	}
	if !p.leadsToAFolder(p.Main) {
		return false, nil
	}
	folder, found, err := look(p.fsys, p.Folder)
	switch {
	case err != nil:
		return false, err
	case !found:
		p.step(Step{Op: MakeDir, Path: p.Folder, Mode: folderMode})
	case folder.Link && leadToOne(p.fsys, p.Folder, p.Main):
		// Claude Code does not take the main account's folder for its own when it
		// is told of it by a path: it misses the user's MCP servers there, and
		// writes a second state file.
		p.conflict(p.Folder, "leads to %s, the main account's folder, and the account needs one of its own there. "+movedByHand, p.Main)
		return false, nil
	case folder.Link || !folder.Folder:
		p.conflict(p.Folder, "is not an ordinary folder, and the account needs one of its own there. "+movedByHand)
		return false, nil
	case leadToOne(p.fsys, p.Folder, p.Main):
		p.conflict(p.Folder, "is the folder that %s leads to, so it is the main account's own. Choose another name.", p.Main)
		return false, nil
	}
	return true, nil
}

// leadsToAFolder reports whether path, which exists, is a folder or a link to
// one. Where it is neither, that is a conflict.
//
// Only of a link that leads nowhere may a text say that it can be removed, and
// the text says where it led. Anything else has no Target, and can be a folder
// with the user's files in it, which the system will not open for Loadline.
func (p *planner) leadsToAFolder(path string) bool {
	led, err := p.fsys.Follow(path)
	if errors.Is(err, fs.ErrNotExist) {
		if target, targetErr := p.fsys.Target(path); targetErr == nil {
			p.conflict(path, "is a link to %s, which cannot be found. Bring that back or remove the link, and re-run.", target)
			return false
		}
	}
	switch {
	case err != nil:
		p.conflict(path, "cannot be opened by Loadline (%v). Nothing was changed.", err)
		return false
	case !led.Folder:
		p.conflict(path, "is not a folder. "+movedByHand)
		return false
	}
	return true
}

// sharedDir plans the link to one of the SharedDirs. In the main account's
// folder it may be a link of the user's own, to wherever they keep it, and is
// linked to by its name there.
func (p *planner) sharedDir(name string) error {
	main, account := filepath.Join(p.Main, name), filepath.Join(p.Folder, name)
	_, found, err := look(p.fsys, main)
	switch {
	case err != nil:
		return err
	case !found:
		p.step(Step{Op: MakeDir, Path: main, Mode: folderMode})
	case !p.leadsToAFolder(main):
		return nil
	}
	link := Step{Op: LinkDir, Path: account, Target: main}
	entry, found, err := look(p.fsys, account)
	switch {
	case err != nil:
		return err
	case !found:
		p.step(link)
	case shares(p.fsys, account, main):
	case entry.Link:
		p.linkElsewhere(account, main)
	case !entry.Folder:
		p.conflict(account, "already exists and is not a link to %s. "+movedByHand, main)
	default:
		names, err := p.fsys.Names(account)
		if err != nil {
			return err
		}
		if len(names) > 0 {
			p.conflict(account, "already exists and is not a link to %s: it is a folder that holds %s. "+movedByHand, main, slices.Min(names))
			return nil
		}
		p.step(Step{Op: RemoveEmptyDir, Path: account})
		p.step(link)
	}
	return nil
}

// linkElsewhere tells of a link that does not lead to main. One that cannot be
// followed might lead there for all that Loadline knows, so nothing is said of
// where it leads.
func (p *planner) linkElsewhere(account, main string) {
	if _, err := p.fsys.Follow(account); err != nil {
		p.conflict(account, "cannot be followed to %s (%v). "+movedByHand, main, err)
		return
	}
	p.conflict(account, "already exists and is not a link to %s. "+movedByHand, main)
}

// history plans the prompt history, one file with a name in each folder. It
// never keeps the rest from being shared: where it cannot be, that is a
// warning.
func (p *planner) history() error {
	main, account := filepath.Join(p.Main, historyFile), filepath.Join(p.Folder, historyFile)
	mainEntry, mainFound, err := look(p.fsys, main)
	if err != nil {
		return err
	}
	accountEntry, accountFound, err := look(p.fsys, account)
	if err != nil {
		return err
	}
	const ordinaryAlone = "%s is not shared: %s is not an ordinary file, and only one can have a name in both folders. "
	sharedByLink := (mainEntry.Link || accountEntry.Link) && leadToOne(p.fsys, account, main) ||
		!mainFound && accountEntry.Link && shares(p.fsys, account, main)
	switch {
	case sharedByLink:
	case mainEntry.Link || mainEntry.Folder:
		p.warn(ordinaryAlone+"Loadline leaves it as it is.", historyFile, main)
		return nil
	case accountEntry.Link || accountEntry.Folder:
		p.warn(ordinaryAlone+movedByHand, historyFile, account)
		return nil
	}
	if !mainFound {
		p.step(Step{Op: WriteNew, Path: main, Mode: fileMode})
	}
	if sharedByLink {
		return nil
	}
	if accountFound {
		if mainFound {
			same, err := p.fsys.SameFile(account, main)
			if err != nil || same {
				return err
			}
		}
		backup := filepath.Join(p.Folder, backupPrefix+p.now.Format(backupStamp)+"-"+randomPart)
		p.step(Step{Op: MoveAside, Path: account, Target: backup, Shared: main})
		p.warn("%s is a file of its own and not %s, so prompts typed on this account can be missing from the shared history. "+
			"Once the two are linked, look for them in %s: Loadline keeps that file and merges nothing.", account, main, backup)
	}
	p.step(Step{Op: HardLink, Path: account, Target: main})
	return nil
}

// memory plans the CLAUDE.md that imports the main account's.
func (p *planner) memory() error {
	path := filepath.Join(p.Folder, memoryFile)
	_, found, err := look(p.fsys, path)
	if err != nil {
		return err
	}
	if !found {
		newline := "\n"
		if p.Windows {
			newline = "\r\n"
		}
		p.step(Step{Op: WriteNew, Path: path, Content: []byte(memoryImport + newline), Mode: fileMode})
		return nil
	}
	shared, err := sharesMemory(p.fsys, p.Main, p.Folder)
	switch {
	case err != nil:
		p.warn("Loadline does not see that this account follows the main account's %s, and leaves %s as it is: %v", memoryFile, path, err)
	case !shared:
		p.warn("%s does not clearly import the main account's, so this account may miss the instructions there. "+
			"Loadline leaves the file as it is. To share them, put the line %s at its top.", path, memoryImport)
	}
	return nil
}

// look inspects path, and reports false where nothing has that name.
func look(fsys FS, path string) (fspath.Entry, bool, error) {
	entry, err := fsys.Inspect(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fspath.Entry{}, false, nil
	case err != nil:
		return fspath.Entry{}, false, err
	}
	return entry, true, nil
}

// leadToOne reports whether a and b, every link followed, are one file or
// folder.
func leadToOne(fsys FS, a, b string) bool {
	first, err := fsys.Follow(a)
	if err != nil {
		return false
	}
	second, err := fsys.Follow(b)
	return err == nil && first.ID == second.ID
}

// shares reports whether path, which exists, leads to main, by whatever way, or
// main leads to path. Where path leads nowhere, as while main does not exist
// yet, the path that the link holds tells: it has main's name, in the folder
// that main is in.
func shares(fsys FS, path, main string) bool {
	if led, err := fsys.Follow(path); err == nil {
		wanted, err := fsys.Follow(main)
		return err == nil && led.ID == wanted.ID
	}
	target, err := fsys.Target(path)
	if err != nil {
		return false
	}
	folder, name := lastName(target)
	return pathkey.Key(name) == pathkey.Key(filepath.Base(main)) && leadToOne(fsys, folder, filepath.Dir(main))
}

// lastName parts path, as a link can hold it, into its last name and the folder
// before that. A separator or a "." at its end says nothing. A ".." stays:
// filepath.Clean would take it out together with the name before it, which the
// system follows first where that is a link.
func lastName(path string) (folder, name string) {
	for {
		folder, name = filepath.Split(strings.TrimRightFunc(path, pathkey.IsSeparator))
		if name != "." {
			return folder, name
		}
		path = folder
	}
}
