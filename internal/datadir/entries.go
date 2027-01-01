package datadir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filehold"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/fsperm"
)

// ownNames are the entries Loadline makes in the data directory: the token,
// the installed binary's folder, the spool, the server's log, the history
// and the files SQLite keeps beside it, the stamps the server and the status
// line leave, the file a server holds locked while it holds the history,
// on macOS and under LOADLINE_HOME the config file, and the dashboard's
// browser profile.
var ownNames = []string{
	"token", "bin", "spool", "loadline.log",
	"loadline.db", "loadline.db-wal", "loadline.db-shm", "loadline.db-journal",
	"ensure.stamp", "opened.stamp", "server.lock", configFile, browserProfile,
}

const (
	// configFile is the name of the config file, which is in the data
	// directory on macOS and under LOADLINE_HOME.
	configFile = "config.json"
	// tokenTempPrefix starts the names of the files a token is written to
	// before it is linked into place.
	tokenTempPrefix = ".token-"
	// rotatedLogPrefix starts the names of the logs the server rotated out,
	// which end in their number.
	rotatedLogPrefix = "loadline.log."
)

// Owns reports whether name is an entry Loadline makes in the data
// directory. Anyone can give a file such a name, so the checks go on to judge
// what the entry is (ours, tree.walk) and whose (ownerProblem).
func Owns(name string) bool {
	if slices.Contains(ownNames, name) || strings.HasPrefix(name, tokenTempPrefix) || configCopy(name) || remakingAside(name) {
		return true
	}
	n, ok := strings.CutPrefix(name, rotatedLogPrefix)
	if !ok {
		return false
	}
	_, err := strconv.ParseUint(n, 10, 32)
	return err == nil
}

// configCopy reports whether name is one that an edit of the config file
// (fileedit.Apply) gives a file beside it: a backup, or the new text before it
// is put in place.
func configCopy(name string) bool {
	return fileedit.IsBackup(configFile, name) || fileedit.IsTemporary(configFile, name)
}

// tempNames are the names of the files Loadline writes before it puts them
// in place under their own: the token's (config), a spooled event's
// (spool) and the installed binary's (install), each a prefix and a
// suffix around what os.CreateTemp makes unique. The config file's are
// fileedit's (fileedit.IsTemporary).
var tempNames = [...]struct{ prefix, suffix string }{
	{tokenTempPrefix, ""},
	{".put-", ".tmp"},
	{".loadline-", ".tmp"},
}

// Temporary reports whether name is that of a file Loadline writes before it
// puts it in place under its own name. Such a file belongs to the process
// writing it, which may be another Loadline process at work right now, and
// which renames, links or deletes it at any moment. The preparation and the
// check of the data directory look at its names first, and refuse one that
// is also a file elsewhere (judgeTemporary). One with that name alone they
// judge where it is, by its owner and its access list, and the preparation
// takes others off it (repairTemporary). Any of them passes over a file
// that goes meanwhile (isGoneOrGoing), and refuses one whose permissions
// keep the user from reading or changing them (temporaryRefusal).
func Temporary(name string) bool {
	for _, temp := range tempNames {
		if strings.HasPrefix(name, temp.prefix) && strings.HasSuffix(name, temp.suffix) {
			return true
		}
	}
	return fileedit.IsTemporary(configFile, name)
}

// systemNames are the files Windows Explorer and the macOS Finder leave in a
// folder its user has looked at, which do not make it anyone else's.
var systemNames = []string{".DS_Store", "desktop.ini", "Thumbs.db"}

// systemFile reports whether entry is a file the system leaves. A folder or
// a link by one of their names is someone else's: no system makes one.
func systemFile(entry fs.DirEntry) bool {
	return slices.Contains(systemNames, entry.Name()) && entry.Type().IsRegular()
}

// ours reports whether entry, in the data directory, is one of Loadline's
// (Owns) or a file the system leaves there. Under the name of a copy of the
// config file (configCopy) that is a file alone, since an edit makes nothing
// else: a folder is someone else's, with all it holds. A link passes here, for
// the walk to refuse as the link it is.
func ours(entry fs.DirEntry) bool {
	if configCopy(entry.Name()) {
		return entry.Type()&^(fs.ModeSymlink|fs.ModeIrregular) == 0
	}
	return Owns(entry.Name()) || systemFile(entry)
}

// foreignEntry returns the name of the first entry of dir that is neither
// Loadline's nor a file the system leaves, or "" when there is none or dir
// does not exist.
func foreignEntry(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the data directory: %w", err)
	}
	for _, entry := range entries {
		if !ours(entry) {
			return entry.Name(), nil
		}
	}
	return "", nil
}

// foreignProblem reports dir, which holds name, as one Loadline must not
// take: making it private would take other users' access to everything in
// it away.
func foreignProblem(dir, name string) string {
	return dir + " holds " + name + ", which is not Loadline's: LOADLINE_HOME must be a folder of Loadline's own, " +
		"since Loadline makes it, and all it holds, private; set LOADLINE_HOME to a new folder"
}

// CheckLink returns the error install and the server refuse path with when
// it is a link, or nil when it is not or does not exist. Writing through a
// link among Loadline's own files would put them, the binary every hook runs
// among them, wherever it points.
func CheckLink(path string) error {
	path = filepath.Clean(path)
	entry, err := inspect(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return err
	case entry.Link:
		return errors.New(linkProblem(path, entry))
	}
	return nil
}

// linkProblem reports path, one of Loadline's own files or folders, which
// Inspect read as entry, a link, in the words its kind calls for.
func linkProblem(path string, entry fspath.Entry) string {
	const advice = "remove it, then run loadline install"
	switch entry.Reparse {
	case fspath.CloudFile:
		return cloudFileProblem(path, entry.Tag)
	case fspath.OtherReparse:
		return unknownReparseProblem(path, entry.Tag) + advice
	default:
		return path + " is a link, which Loadline's own files must never be: " + advice
	}
}

// unknownReparseProblem starts the report of path, a reparse point with tag
// of a kind Loadline does not know, whose advice the caller adds.
func unknownReparseProblem(path string, tag uint32) string {
	return fmt.Sprintf("%s is a reparse point of a kind Loadline does not know (tag 0x%08X), which may lead somewhere else: ", path, tag)
}

// cloudFileProblem reports path, a reparse point with tag that a cloud
// service keeps in sync, though Windows did not say which service, or which
// folder of its holds path.
func cloudFileProblem(path string, tag uint32) string {
	return fmt.Sprintf("%s is kept in sync with the cloud (tag 0x%08X), so the token and the binary every hook runs would be copied there: "+
		`set LOADLINE_HOME to a folder no cloud service keeps in sync, such as the default %%LOCALAPPDATA%%\loadline`, path, tag)
}

func moreNamesProblem(path string) string {
	return path + " has another name, a hard link, which Loadline's own files must never have, since making it " +
		"private would change the file under its other name too: remove it, then run loadline install"
}

// foreignOwner is fsperm.ForeignOwner. Tests replace it: an account that is
// not elevated, or not root, cannot give a file another owner.
var foreignOwner = fsperm.ForeignOwner

// inspect is fspath.Inspect. Tests replace it: no volume at hand gives two
// files IDs that differ only above their low 64 bits, as ReFS can, and no
// reparse point a test can make, but a link, lets the system open the path
// through it, as one its filter handles does.
var inspect = fspath.Inspect

// betweenLookAndCount runs in each attempt of judgeTemporary, between its
// look at a temporary name and its count of that file's names in the
// folder. Tests replace it: nothing else can change a file's names at that
// moment.
var betweenLookAndCount = func(string) {}

// afterTemporaryJudged runs in the walk Make makes, between judgeTemporary's
// verdict on a temporary name and repairTemporary. Tests replace it: nothing
// else can start the file's deletion at that moment.
var afterTemporaryJudged = func(string) {}

// tree is what a walk of Loadline's paths in the data directory found.
type tree struct {
	// paths are Loadline's files and folders, each folder before what it
	// holds.
	paths []string
	// link is the first link among them, or the first file with another
	// name when moreNames is set, where the walk stopped, or "". linked is
	// what the walk read of it.
	link      string
	linked    fspath.Entry
	moreNames bool
	// locked is the first folder among them that the user may not list, or
	// "": what it holds is not in paths.
	locked string
	// profile is the dashboard's browser profile when the walk found it, or
	// "". It is among paths, and what it holds is not (browserProfile).
	profile string
	// unjudged reports a temporary name the walk could not judge
	// (goneOrGoing), or a moved spool it could not look into (walkAnew). Either
	// may lead to a file elsewhere too: no list may be passed down to it.
	unjudged bool
	// temporary are the files still being written (Temporary) that the walk
	// found under that name alone, which are their writers'. They are not
	// among paths.
	temporary []string
}

// linkProblem reports what the walk stopped at, or "" when it went through.
func (t tree) linkProblem() string {
	switch {
	case t.link == "":
		return ""
	case t.moreNames:
		return moreNamesProblem(t.link)
	}
	return linkProblem(t.link, t.linked)
}

// ownPaths walks what Loadline keeps in dir: each entry it owns, the files
// the system leaves there, which are made private with it, and everything
// below the folders among them, except the regular files that are still
// being written (Temporary), which it judges by their names
// (judgeTemporary), noting in temporary those with that name alone, and
// what the dashboard's browser profile holds, which the browser keeps
// (browserProfile). It follows no link: it stops at the first, and at the
// first file with a name elsewhere. A dir that does not exist holds nothing,
// and an entry that goes while it looks, as a spooled event does once
// drained, is left out.
//
// fix, when it is set, may change each path as the walk comes to it and,
// for a folder, once the walk is through it, and each of temporary as the
// walk judges it (repair), but never the browser profile, and never a
// folder that holds a temporary name the walk could not judge. Without it,
// a folder the user may not list is noted in locked, not an error.
func ownPaths(dir string, fix *repair) (tree, error) {
	var found tree
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return found, nil
	}
	if err != nil {
		return found, fmt.Errorf("read the data directory: %w", err)
	}
	// The copies of the config file come first. One can be the same file as
	// config.json, and the refusal says to remove the name the walk stops at:
	// that has to be the copy, never the config file with the user's settings.
	slices.SortStableFunc(entries, func(a, b fs.DirEntry) int {
		switch first, second := configCopy(a.Name()), configCopy(b.Name()); {
		case first == second:
			return 0
		case first:
			return -1
		default:
			return 1
		}
	})
	for _, entry := range entries {
		if !ours(entry) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if entry.Name() == browserProfile {
			err = found.judgeProfile(path)
		} else {
			err = found.walkAnew(path, entry.Type(), fix)
		}
		if err != nil || found.link != "" {
			return found, err
		}
	}
	return found, nil
}

// repair is what Make does to Loadline's paths as it walks them.
type repair struct {
	// before runs on each path once it is known to be no link, before the
	// walk looks into it, so that a folder whose list keeps the user out
	// can be listed.
	before func(path string, entry fspath.Entry) error
	// temporary runs in place of before on each file still being written
	// that the walk found under that name alone (tree.temporary), so that
	// what it does to the file reaches no other name.
	temporary func(path string) error
	// after runs on each folder once the walk has been through what it
	// holds and found nothing there to refuse.
	after func(path string) error
}

// judgeNames tells what path itself is, and returns errMoreNames when it is
// a file with a name besides its own and its own temporary ones (leftovers).
// A second name puts the file wherever that name is too, and whatever is
// done to it here is done to it there. A temporary name beside it in its own
// folder is no such name: the token is written under one and then linked
// into place, and that name stays when its writer is ended before it
// removes it, or cannot remove it while a scanner holds the file. A copy of
// the config file has none of its own: any second name is refused. When tidy
// is set, judgeNames tries to remove those leftovers, as far as it can for
// a moment, and judges the file again.
func judgeNames(path string, tidy bool) (fspath.Entry, error) {
	entry, err := inspect(path)
	if err != nil || entry.Link || entry.Folder || entry.Names == 1 {
		return entry, err
	}
	own, err := leftovers(path, entry.ID)
	if err != nil {
		return entry, err
	}
	if tidy && len(own) > 0 {
		for _, name := range own {
			_ = settleWithin(leftoverBudget, func() error { return os.Remove(name) })
		}
		return judgeNames(path, false)
	}
	if entry.Names > uint64(len(own))+1 {
		return entry, errMoreNames
	}
	return entry, nil
}

// leftovers returns the temporary names in path's folder (Temporary) that
// are names of the file id tells of, path's own. A copy of the config file
// (configCopy) has none, and its temporary name is never one: an edit renames
// its file into place, and never links it, so someone else gave the file its
// second name, and it is not Loadline's to remove.
func leftovers(path string, id fspath.FileID) ([]string, error) {
	if configCopy(filepath.Base(path)) {
		return nil, nil
	}
	return namesIn(filepath.Dir(path), id, func(name string) bool {
		return Temporary(name) && !fileedit.IsTemporary(configFile, name)
	})
}

// namesIn returns the names in dir of the file id tells of, among those of
// its regular files that pass keep.
func namesIn(dir string, id fspath.FileID, keep func(name string) bool) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var names []string
	for _, entry := range entries {
		if !keep(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		name := filepath.Join(dir, entry.Name())
		// One that cannot be looked at, as while its writer deletes it, is
		// not counted: the walk then waits for it to go (settle).
		if other, err := inspect(name); err == nil && other.ID == id {
			names = append(names, name)
		}
	}
	return names, nil
}

// anyName keeps every name in namesIn.
func anyName(string) bool { return true }

// temporaryVerdict is what judgeTemporary makes of a temporary name.
type temporaryVerdict uint8

const (
	// inPlace is a file with that name alone, or all of whose names are in
	// its folder: the token while its writer links it into place, and after,
	// when the writer left the temporary name behind (judgeNames). It is its
	// writer's: only one with that name alone is put right where it is
	// (repairTemporary).
	inPlace temporaryVerdict = iota + 1
	// linkedElsewhere is a file with a name in another folder, or, under the
	// config file's temporary name, any second name, which every look found for
	// as long as the walk waits, and two looks at least (settle). No writer
	// makes one, and whatever is done to the file here is done to it there.
	linkedElsewhere
	// goneOrGoing is a name whose file went, or was replaced by a folder,
	// since its folder was listed, or that Windows would not let the walk
	// look at for as long as it waits, as while the file's deletion is
	// pending. What its file is, and where else it is, goes unjudged.
	goneOrGoing
	// aLink is a link, which no writer makes.
	aLink
)

// isGoneOrGoing reports whether err, from a look at a temporary name
// (Temporary), says that the name's file has gone (fs.ErrNotExist), or that
// Windows still refused the look once it had waited (settle). The look asks
// for the right to read the file's attributes alone, which the right to
// list its folder gives, whatever the file's own permissions say: only a
// deletion still pending refuses it (filehold.Transient).
//
// Every step on a temporary name keeps to one rule: its writer may rename,
// link or delete the file at any moment, so a file that has gone, or is
// going, is passed over, never an error. The look at its names
// (judgeTemporary) tells that by itself. The steps after it, the read of its
// owner (ownerProblem) and of its access list (entryProblem,
// clearOwnEntries) and the change of that list (clearOwnEntries), Windows
// refuses alike to a file being deleted and to one whose permissions keep
// the user out: when a refusal of theirs lasts, the file is looked at again
// (temporaryRefusal), and one the look finds there is refused, never passed
// over.
func isGoneOrGoing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || filehold.Transient(err)
}

// temporaryRefusal tells what err, from a step on path, a temporary name,
// after the look at its names, makes of the file: nothing, when it has gone,
// and what a look at it again tells when Windows refused the step for as
// long as it waited (keptOut), or err as it is.
func temporaryRefusal(path string, err error) (string, error) {
	switch {
	case err == nil, errors.Is(err, fs.ErrNotExist):
		return "", nil
	case !filehold.Transient(err):
		return "", err
	}
	return keptOut(path)
}

// keptOut looks again at path, a temporary name, whose file Windows would
// not let a step after the look at its names read or change the
// permissions of: nothing, when the look finds it gone or refused too, as
// only a deletion still pending refuses it (isGoneOrGoing), and the step
// passes over the file, or the sentence that refuses it, when the look
// finds it there, so that its permissions keep the user out
// (keptOutProblem).
//
// The look is fspath.Inspect itself, not inspect, which tests replace to
// have the walk find a file other than it is: this one must find the file
// as it is.
func keptOut(path string) (string, error) {
	_, err := fspath.Inspect(path)
	switch {
	case isGoneOrGoing(err):
		return "", nil
	case err != nil:
		return "", err
	}
	return keptOutProblem(path), nil
}

// notPrivate opens every sentence that refuses a file or folder whose
// permissions the user may not both read and change.
const notPrivate = " does not let you both read and change who may use it, so Loadline cannot make sure it is private; "

// keptOutProblem refuses path, a file still being written (Temporary) whose
// permissions the user may not both read and change, as when an OWNER
// RIGHTS entry takes away its owner's right to read them or to change
// them, or it belongs to someone else and keeps them out: Loadline can then
// either not tell whether it lets others in, or not keep them out of it.
// The user may remove it, since its folder, which is private, is theirs,
// unless it is read-only and its list takes from them the right to change
// its attributes, which only an administrator may then do. A file being
// written that goes is written again under a name of its own.
//
// A temporary copy of the config file (configCopy) may hold the user's own
// settings, which must not be lost: it is never offered for plain
// removal, but put through the keep-and-look path, as its own name is.
func keptOutProblem(path string) string {
	if configCopy(filepath.Base(path)) {
		return path + notPrivate + ownerClause(path) + ": have an administrator " + takeOverAdvice(path) +
			", which lets you see it; then remove it unless you know that what it holds is yours, then run loadline install"
	}
	return path + notPrivate + ownerClause(path) +
		": remove it, or have an administrator remove it if you cannot, then run loadline install"
}

// ownRefusal tells what err, from a step on path, one of Loadline's own files
// or folders in dir, the data directory, makes of it (ownKeptOutProblem).
func ownRefusal(dir, path string, err error) error {
	return refusalSentence(path, err, func() string { return ownKeptOutProblem(dir, path) })
}

// profileRefusal is ownRefusal for the dashboard's browser profile, which
// Loadline never repairs and so always has removed and made again
// (profileKeptOutProblem), rather than taken over and kept.
func profileRefusal(path string, err error) error {
	return refusalSentence(path, err, func() string { return profileKeptOutProblem(path) })
}

// refusalSentence tells what err, from a step on path, one of Loadline's own
// files or folders, makes of it. When Windows refused the step for as long as
// it waited (settle), the path is looked at again: one the look finds there
// keeps the user out by its permissions, and is refused with sentence; one
// that has gone is nothing to refuse. When the look is refused too, a deletion
// is still pending, so err stays as it is, as an error that is no refusal
// does. The look is waited out, as the step was: a file whose deletion becomes
// pending between the step and the look is not mistaken for one that keeps the
// user out.
//
// As in keptOut, the look is fspath.Inspect itself.
func refusalSentence(path string, err error, sentence func() string) error {
	if !errors.Is(err, fs.ErrPermission) {
		return err
	}
	lookErr := settle(func() error {
		_, e := fspath.Inspect(path)
		return e
	})
	switch {
	case errors.Is(lookErr, fs.ErrNotExist):
		return nil
	case lookErr != nil:
		return err
	}
	return errors.New(sentence())
}

// ownKeptOutProblem refuses path, one of Loadline's own files or folders in
// dir, the data directory, whose permissions the user may not both read and
// change, as when an OWNER RIGHTS entry takes either right from its owner.
// Loadline can then not tell who else it lets in, or not take them off, and
// forces neither: a file whose owner cannot be read may be anyone's, and a
// list that cannot be read could not be put back.
//
// Following the sentence to the letter must cost the user nothing of their
// own, and must not have them trust what they have not checked. When its owner
// can be read, it is theirs (anyone else's is refused earlier, by
// ownerProblem): an administrator puts the permissions right (takeOverAdvice),
// which keeps what it holds, and a file Loadline makes again may instead go
// (removal).
//
// When the owner cannot be read, someone else may have put it there under a
// name of Loadline's, so the user is never asked to keep it (unreadTail). The
// token, the installed binary and a spooled event hold nothing of the user's
// own, so the user removes them and install makes each again: removing works
// whatever the file's list, since its folder is theirs. Everything else may
// hold the user's own data, which removing would lose and a move cannot reach,
// so the whole data directory is renamed aside, which keeps all it holds,
// once the server and the dashboard have let its files go.
func ownKeptOutProblem(dir, path string) string {
	if name, err := ownerName(path); err == nil {
		advice := "have an administrator " + takeOverAdvice(path) + ", which keeps what it holds"
		if remove := removal(dir, path); remove != "" {
			advice += ", or " + remove
		}
		return path + notPrivate + "it belongs to " + name + ": " + advice + "; then run loadline install"
	}
	return path + notPrivate + "its owner cannot be read, so someone else may have put it there: " + unreadTail(dir, path)
}

// unreadTail ends the refusal of path, one of Loadline's own files or folders
// in dir whose owner cannot be read. The token, the installed binary and a
// spooled event hold nothing of the user's own and install makes each again,
// so they are removed; everything else may hold the user's own data, so the
// data directory is renamed aside instead, which keeps all it holds and loses
// nothing, once the server and the dashboard have let its files go.
func unreadTail(dir, path string) string {
	switch {
	case path == filepath.Join(dir, "token"):
		return "remove it, then run loadline install, which makes a new one"
	case path == filepath.Join(dir, "bin", "loadline.exe"):
		return "remove it once nothing runs it, if you have another copy of Loadline to run loadline install from, which puts it back"
	case filepath.Dir(path) == filepath.Join(dir, "spool") && eventName.MatchString(filepath.Base(path)):
		return "remove it, which loses one hook event that the history does not have yet, then run loadline install"
	}
	return "run loadline stop and close the dashboard, rename the data directory " + dir +
		", which keeps all it holds, then run loadline install, which makes a new one with an empty history, " +
		"and with default settings if your config file was in it"
}

// profileKeptOutProblem refuses path, the dashboard's browser profile, whose
// permissions the user may not both read and change. Loadline never repairs
// the profile, whatever its owner: it has it removed and makes a new one. So
// it does here too, rather than have it taken over and kept, which a second
// refusal would then undo.
func profileKeptOutProblem(path string) string {
	return path + " does not let you both read and change who may use it, so Loadline cannot make sure the dashboard's " +
		"browser profile there can be trusted: remove it, or have an administrator remove it if you cannot, " +
		"and Loadline makes it again; then run loadline install"
}

// takeOverAdvice says what an administrator can do to path, whose permissions
// its owner may not change: take it over for Administrators, whom Loadline
// trusts with its files (fsperm.ForeignOwner), and then reset its permissions
// to what the folder above passes down. A list that keeps its owner from it
// need not let an administrator change it either, so that a reset alone can
// be refused. They may always take a file over, and Windows then turns off
// the OWNER RIGHTS entries that kept its owner out.
//
// The reset gives the user full control only where the folder above, being
// private, passes that down. In one that is not private yet they are to be
// given it, which the advice says without a command, as fsperm.TakeOverAdvice
// does for the data directory itself, and so it does where a shell could read
// path as another (fsperm.PasteUnsafe). A bare grant would leave in force a
// denial the list may hold, so the words say to take that off first.
func takeOverAdvice(path string) string {
	if private, err := fsperm.EntryPrivate(filepath.Dir(path)); err != nil || !private || fsperm.PasteUnsafe(path) {
		return "take it over for Administrators with takeown /a, take off whatever denies you access, " +
			"and give you full control of it with icacls"
	}
	return `run takeown /f "` + path + `" /a and then icacls "` + path + `" /reset`
}

// eventName is the name a spooled event has: when it happened, in
// nanoseconds, and 8 random hexadecimal digits (spool).
var eventName = regexp.MustCompile(`^[0-9]+-[0-9a-f]{8}\.json$`)

// removal says how path, one of Loadline's own files in dir, the data
// directory, can be removed, and what that costs, or returns "" for one that
// should stay. Without an event that waits in the spool, the history lacks
// that one event, and install puts the binary back. Everything else stays:
// the history, the config file and its copies, the logs and the token, which
// running hooks hold, and whatever has another name than Loadline gives an
// event. Only Windows keeps an owner from a file's permissions, so the binary
// has its name there.
func removal(dir, path string) string {
	switch {
	case path == filepath.Join(dir, "bin", "loadline.exe"):
		return "remove it once nothing runs it, if you have another copy of Loadline to run loadline install from"
	case filepath.Dir(path) == filepath.Join(dir, "spool") && eventName.MatchString(filepath.Base(path)):
		return "remove it, which loses one hook event that the history does not have yet"
	}
	return ""
}

// judgeTemporary tells what is under path, a temporary name that its
// folder's listing gave as a regular file, and changes nothing. A look at
// the file and a count of its names in the folder make one attempt. A count
// short of the names the look found is no verdict yet, since the file's
// writer may have removed one of them meanwhile: the attempt is made again
// (settle), and only a shortfall that lasts is a name elsewhere. Under the
// config file's temporary name any second name counts as one elsewhere. A
// healthy file, whose count matches at once, or which has one name, is never
// waited for.
func judgeTemporary(path string) (fspath.Entry, temporaryVerdict, error) {
	var entry fspath.Entry
	err := settle(func() (err error) {
		entry, err = inspect(path)
		if err != nil || entry.Link || entry.Folder || entry.Names == 1 {
			return err
		}
		if fileedit.IsTemporary(configFile, filepath.Base(path)) {
			// An edit renames its file into place, and never links it.
			return errMoreNames
		}
		betweenLookAndCount(path)
		names, err := namesIn(filepath.Dir(path), entry.ID, anyName)
		switch {
		case err != nil:
			return err
		case uint64(len(names)) < entry.Names:
			return errMoreNames
		}
		return nil
	})
	switch {
	case isGoneOrGoing(err):
		return entry, goneOrGoing, nil
	case errors.Is(err, errMoreNames):
		return entry, linkedElsewhere, nil
	case err != nil:
		return entry, 0, err
	case entry.Link:
		return entry, aLink, nil
	case entry.Folder:
		return entry, goneOrGoing, nil
	}
	return entry, inPlace, nil
}

// judge tells what path itself is, and adds it to the paths when it is no
// link and has no name elsewhere (judgeNames, which tidies when tidy is
// set). judged is false when the walk is to go no further with path: it is
// gone, or it is what the walk stopped at.
func (t *tree) judge(path string, tidy bool) (entry fspath.Entry, judged bool, err error) {
	// What the path itself is, read even when its own list keeps the user
	// out, as one in a folder that was just made listable may.
	err = settle(func() (err error) {
		entry, err = judgeNames(path, tidy)
		return err
	})
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return entry, false, nil
	case errors.Is(err, errMoreNames):
		t.link, t.moreNames = path, true
		return entry, false, nil
	case err != nil:
		return entry, false, err
	case entry.Link:
		t.link, t.linked = path, entry
		return entry, false, nil
	}
	t.paths = append(t.paths, path)
	return entry, true, nil
}

// judgeProfile adds path, the dashboard's browser profile, judged itself as
// any of Loadline's folders is, and neither changes it nor goes below it
// (browserProfile).
func (t *tree) judgeProfile(path string) error {
	_, judged, err := t.judge(path, false)
	if judged {
		t.profile = path
	}
	return err
}

// judgeTemporaryName judges path, a regular file that is still being
// written (Temporary), by its names (judgeTemporary), notes what the walk
// is to refuse, or could not judge, and adds the file to temporary, and
// reports it alone, when it has that name alone. It adds no path: the file
// is its writer's.
func (t *tree) judgeTemporaryName(path string) (alone bool, err error) {
	entry, verdict, err := judgeTemporary(path)
	if err != nil {
		return false, err
	}
	switch verdict {
	case aLink:
		t.link, t.linked = path, entry
	case linkedElsewhere:
		t.link, t.moreNames = path, true
	case goneOrGoing:
		t.unjudged = true
	case inPlace:
		// A file with a second name, even one in this folder, as the token
		// has while it is linked into place, is not put right under this
		// one: what was done to it here would be done to it under the other
		// too.
		if entry.Names == 1 {
			t.temporary = append(t.temporary, path)
			return true, nil
		}
	}
	return false, nil
}

// walkAnew is walk, begun again while another run of Loadline's makes the spool
// anew: the spool can't be listed while it is being moved (remakeSpool), and then it
// is gone. What is there next is judged from the start, and nothing that stays away
// is waited for. What can't be looked into of a moved spool is passed over without
// another try, since nothing reads from it and a later Make removes it; the one try
// may still wait for a removal that is pending (settle).
func (t *tree) walkAnew(path string, typ fs.FileMode, fix *repair) error {
	mayPass := func(err error) bool {
		return errors.Is(err, fs.ErrNotExist) || filehold.IsSharingViolation(err)
	}
	was := *t
	return settleWhile(mayPass, settleBudget, func() error {
		*t = was
		err := t.walk(path, typ, fix)
		if remakingAside(filepath.Base(path)) && filehold.Transient(err) {
			t.unjudged = true
			return nil
		}
		return err
	})
}

// walk adds path, whose type its folder's listing gave as typ, and when it
// is a folder, everything below it, stopping at the first link or file with
// a name elsewhere. A regular file that is still being written it judges by
// its names, and leaves to its writer but for what fix does to one with
// that name alone.
func (t *tree) walk(path string, typ fs.FileMode, fix *repair) error {
	if Temporary(filepath.Base(path)) && typ.IsRegular() {
		alone, err := t.judgeTemporaryName(path)
		if err != nil || !alone || fix == nil {
			return err
		}
		afterTemporaryJudged(path)
		return fix.temporary(path)
	}
	entry, judged, err := t.judge(path, fix != nil)
	if err != nil || !judged {
		return err
	}
	if fix != nil {
		if err := fix.before(path, entry); err != nil {
			return err
		}
	}
	if !entry.Folder {
		return nil
	}
	entries, err := os.ReadDir(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case errors.Is(err, fs.ErrPermission) && fix == nil:
		if t.locked == "" {
			t.locked = path
		}
		return nil
	case err != nil:
		return fmt.Errorf("read %s: %w", path, err)
	}
	// The folder's list, once put right, reaches what the folder holds, as
	// the data directory's does (Make): a name below that went unjudged
	// keeps it as it is, private with the list of its own it was given to be
	// listed, as a refused run leaves it. Later runs find it private, and
	// leave it so.
	unjudgedBefore := t.unjudged
	t.unjudged = false
	defer func() { t.unjudged = t.unjudged || unjudgedBefore }()
	for _, entry := range entries {
		if err := t.walk(filepath.Join(path, entry.Name()), entry.Type(), fix); err != nil || t.link != "" {
			return err
		}
	}
	if fix == nil || t.unjudged {
		return nil
	}
	return fix.after(path)
}
