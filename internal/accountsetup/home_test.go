package accountsetup

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fslink"
	"github.com/dsj7419/loadline/internal/fspath"
)

// testNow is the last second of an hour, so that a second later has another
// hour and minute too.
var testNow = time.Date(2026, 12, 24, 20, 59, 59, 0, time.UTC)

// firstBackup starts the name of a history moved aside at testNow. A dash and
// something random end it, for which a plan has a *.
const firstBackup = "history.jsonl.unlinked-20261224-205959"

// settingsName is the file with the settings of an account.
const settingsName = "settings.json"

// signInFiles are the files of an account that no step may be about.
var signInFiles = []string{".credentials.json", ".claude.json"}

// layoutIn is the layout of the account b in home, with claude in the folder of
// the native install.
func layoutIn(home string) Layout {
	return Layout{
		Home: home, Main: filepath.Join(home, ".claude"), Folder: filepath.Join(home, ".claude-b"),
		Bin: filepath.Join(home, ".local", "bin"), Name: "b", Windows: runtime.GOOS == "windows",
	}
}

// newHome makes a home directory in which the main account has been used, and
// returns the layout of the account b there, which has no folder yet. It has its
// launchers, so that every step in these homes is about the folder.
func newHome(t *testing.T) Layout {
	t.Helper()
	// On some computers the temporary folder is itself behind a link, and Ties says
	// where a way really ends.
	top, err := fspath.FinalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(top, "home")
	for _, name := range []string{
		".claude.json",
		".claude/.credentials.json", ".claude/settings.local.json",
		".claude/CLAUDE.md", ".claude/history.jsonl",
		".claude/skills/moor/SKILL.md", ".claude/agents/pilot.md", ".claude/commands/dock.md", ".claude/rules/tide.md",
		".claude/plugins/config.json", ".claude/projects/harbor-api/session.jsonl", ".claude/file-history/harbor-api/1",
		".claude/todos/1.json",
	} {
		fileAt(t, filepath.Join(home, filepath.FromSlash(name)), "the main account's "+name)
	}
	l := layoutIn(home)
	fileAt(t, filepath.Join(l.Main, settingsName), `{"model": "opus"}`)
	folderAt(t, l.Bin)
	for _, launcher := range Launchers(l) {
		fileAt(t, launcher.Path, string(launcher.Content))
	}
	return l
}

// useAccount puts what only the account has into its folder: its sign-in, its
// settings and what Claude Code keeps there.
func useAccount(t *testing.T, l Layout) {
	t.Helper()
	for _, name := range append([]string{"settings.local.json", "todos/2.json", "shell-snapshots/1.sh"}, signInFiles...) {
		fileAt(t, filepath.Join(l.Folder, filepath.FromSlash(name)), "account b's "+name)
	}
	fileAt(t, filepath.Join(l.Folder, settingsName), `{"model": "sonnet"}`)
}

// setUp makes the account's folder as Apply would, but without it.
func setUp(t *testing.T, l Layout) {
	t.Helper()
	for _, name := range SharedDirs {
		folderAt(t, filepath.Join(l.Main, name))
		folderAt(t, l.Folder)
		linkAt(t, filepath.Join(l.Folder, name), filepath.Join(l.Main, name))
	}
	if err := os.Link(filepath.Join(l.Main, historyFile), filepath.Join(l.Folder, historyFile)); err != nil {
		t.Fatal(err)
	}
	fileAt(t, filepath.Join(l.Folder, memoryFile), memoryImport+"\n")
}

// folderAt makes the folder path, and those above it, unless they are there.
func folderAt(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

// fileAt makes path a file that holds content, and the folders above it.
func fileAt(t *testing.T, path, content string) {
	t.Helper()
	folderAt(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// linkAt makes path a link to the folder target.
func linkAt(t *testing.T, path, target string) {
	t.Helper()
	if err := fslink.LinkDir(path, target); err != nil {
		t.Fatal(err)
	}
}

// moveTo gives path the name to instead.
func moveTo(t *testing.T, path, to string) {
	t.Helper()
	folderAt(t, filepath.Dir(to))
	if err := os.Rename(path, to); err != nil {
		t.Fatal(err)
	}
}

// wantFilesKept checks that every file in before, an earlier tree of top, is
// still there with what it held. The history and the settings may have the name
// of a backup.
func wantFilesKept(t *testing.T, top string, before map[string]string) {
	t.Helper()
	backups := map[string]string{historyFile: ".unlinked-", settingsName: ".loadline-"}
	now := filetest.Tree(t, top)
	for name, was := range before {
		if !strings.HasPrefix(was, filetest.FileOf("")) || now[name] == was {
			continue
		}
		backup, mayMove := backups[path.Base(name)]
		kept := false
		for other, is := range now {
			kept = kept || is == was && strings.HasPrefix(other, name+backup)
		}
		if !mayMove || !kept {
			t.Errorf("%s was %q and is %q now, and no backup holds it", name, was, now[name])
		}
	}
}

// wantShared checks that the account's folder shares everything, through links
// that are named by the paths in l.
func wantShared(t *testing.T, l Layout) {
	t.Helper()
	for _, name := range SharedDirs {
		main := filepath.Join(l.Main, name)
		if got, err := fslink.Target(filepath.Join(l.Folder, name)); err != nil || got != main {
			t.Errorf("%s leads to %q, %v; want %q", name, got, err, main)
		}
	}
	if same, err := fslink.SameFile(filepath.Join(l.Folder, historyFile), filepath.Join(l.Main, historyFile)); err != nil || !same {
		t.Errorf("the two histories are one file: %v, %v; want true", same, err)
	}
	if got := Classify(l.Home, l.Folder, OSFS{}); got != SharingShared {
		t.Errorf("Classify = %d; want SharingShared, %d", got, SharingShared)
	}
}

// everything is what all files in top hold.
func everything(t *testing.T, top string) string {
	t.Helper()
	var all strings.Builder
	for _, is := range filetest.Tree(t, top) {
		if content, isFile := strings.CutPrefix(is, filetest.FileOf("")); isFile {
			all.WriteString(content + "\n")
		}
	}
	return all.String()
}

// movedTo is the name that applied gave a history that it moved aside.
func movedTo(t *testing.T, applied Applied) string {
	t.Helper()
	for _, step := range applied.Steps {
		if step.Op == MoveAside {
			if !regexp.MustCompile(`\.unlinked-\d{8}-\d{6}-[A-Z2-7]{26}$`).MatchString(step.Target) {
				t.Errorf("the history was moved to %s; want a name with a time and something random", step.Target)
			}
			return filepath.Base(step.Target)
		}
	}
	t.Fatalf("the steps done are %q; want one that moved the history", lines(applied.Steps))
	return ""
}

// mustPlan is Plan on the files of this computer.
func mustPlan(t *testing.T, l Layout) Setup {
	t.Helper()
	setup, err := Plan(l, OSFS{}, testNow)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return setup
}

// mustPlanSteps is mustPlan for a home in which nothing is in the way.
func mustPlanSteps(t *testing.T, l Layout) []Step {
	t.Helper()
	setup := mustPlan(t, l)
	if len(setup.Conflicts) > 0 {
		t.Fatalf("Plan found conflicts: %v", setup.Conflicts)
	}
	return setup.Steps
}

// mustApply applies steps, or ends the test.
func mustApply(t *testing.T, steps []Step) Applied {
	t.Helper()
	applied, err := Apply(t.Context(), steps)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return applied
}

// lines are the steps as a user reads them.
func lines(steps []Step) []string {
	said := make([]string, 0, len(steps))
	for _, step := range steps {
		said = append(said, step.String())
	}
	return said
}

// replace has the package call with in place of what call is, one of its
// variables, until the test ends.
func replace[F any](t *testing.T, call *F, with F) {
	t.Helper()
	previous := *call
	*call = with
	t.Cleanup(func() { *call = previous })
}

// fakeFS is an FS of what a test says is there, for what no file system at hand
// holds or refuses. Only the last name of a path can be a link in it.
type fakeFS struct {
	entries map[string]fakeEntry
	// asked are the paths that something was asked about.
	asked map[string]bool
	// read are the paths of the files that were read.
	read  map[string]bool
	files byte
}

// errAFolder is what fakeFS answers when a folder is read as a file.
var errAFolder = errors.New("is a folder")

// errNotAFolder is what fakeFS answers when a file is listed as a folder. Windows
// says then that the path is not there.
var errNotAFolder = func() error {
	if runtime.GOOS == "windows" {
		return fs.ErrNotExist
	}
	return errors.New("is not a folder")
}()

type fakeEntry struct {
	fspath.Entry
	target  string
	names   []string
	content string
	// inspectErr, followErr, targetErr, readErr and sameErr are what the calls
	// answer instead.
	inspectErr, followErr, targetErr, readErr, sameErr error
}

// fakeHome is an FS in which the main account has been used, and the layout of
// the account b there, which has no folder yet, but its launchers.
func fakeHome(t *testing.T) (*fakeFS, Layout) {
	t.Helper()
	l := layoutIn(t.TempDir())
	f := &fakeFS{entries: map[string]fakeEntry{}, asked: map[string]bool{}, read: map[string]bool{}}
	for path := l.Home; path != filepath.Dir(path); path = filepath.Dir(path) {
		f.folder(path)
	}
	f.folder(l.Main)
	for _, name := range SharedDirs {
		f.folder(filepath.Join(l.Main, name), "harbor-api")
	}
	f.file(filepath.Join(l.Main, historyFile), "a prompt")
	f.file(filepath.Join(l.Main, memoryFile), "Be brief.")
	f.file(filepath.Join(l.Main, settingsName), "{}")
	f.launchers(l)
	return f, l
}

// newID is the ID of a file or folder that f does not have yet.
func (f *fakeFS) newID() fspath.FileID {
	f.files++
	return fspath.FullFileID(1, [16]byte{f.files})
}

func (f *fakeFS) folder(path string, names ...string) {
	f.entries[path] = fakeEntry{Entry: fspath.Entry{Folder: true, Names: 1, ID: f.newID()}, names: names}
}

func (f *fakeFS) file(path, content string) {
	f.entries[path] = fakeEntry{Entry: fspath.Entry{Names: 1, ID: f.newID()}, content: content}
}

func (f *fakeFS) link(path, target string) {
	f.entries[path] = fakeEntry{Entry: fspath.Entry{Link: true, Reparse: fspath.NameSurrogate, Names: 1, ID: f.newID()}, target: target}
}

// launchers puts the launchers of the account in l where they belong.
func (f *fakeFS) launchers(l Layout) {
	for _, launcher := range Launchers(l) {
		f.file(launcher.Path, string(launcher.Content))
	}
}

// share gives the account in l everything that Plan sets up.
func (f *fakeFS) share(l Layout) {
	f.folder(l.Folder)
	for _, name := range SharedDirs {
		f.link(filepath.Join(l.Folder, name), filepath.Join(l.Main, name))
	}
	f.entries[filepath.Join(l.Folder, historyFile)] = f.entries[filepath.Join(l.Main, historyFile)]
	f.file(filepath.Join(l.Folder, memoryFile), memoryImport+"\n")
}

// change changes the entry at path, which may be none yet.
func (f *fakeFS) change(path string, change func(*fakeEntry)) {
	entry := f.entries[path]
	change(&entry)
	f.entries[path] = entry
}

func (f *fakeFS) at(path string) (fakeEntry, error) {
	path = filepath.Clean(path)
	f.asked[path] = true
	entry, ok := f.entries[path]
	if !ok {
		return fakeEntry{}, &fs.PathError{Op: "read", Path: path, Err: fs.ErrNotExist}
	}
	return entry, nil
}

func (f *fakeFS) Inspect(path string) (fspath.Entry, error) {
	entry, err := f.at(path)
	return entry.Entry, errors.Join(err, entry.inspectErr)
}

func (f *fakeFS) follow(path string) (fakeEntry, error) {
	entry, err := f.at(path)
	switch {
	case err != nil || entry.followErr != nil:
		return entry, errors.Join(err, entry.followErr)
	case entry.target != "":
		return f.follow(entry.target)
	}
	return entry, nil
}

func (f *fakeFS) Follow(path string) (fspath.Entry, error) {
	entry, err := f.follow(path)
	return entry.Entry, err
}

func (f *fakeFS) Target(path string) (string, error) {
	entry, err := f.at(path)
	if err == nil && entry.target == "" {
		err = fslink.ErrNotALink
	}
	return entry.target, errors.Join(err, entry.targetErr)
}

func (f *fakeFS) Names(path string) ([]string, error) {
	entry, err := f.follow(path)
	if err == nil && !entry.Folder {
		err = errNotAFolder
	}
	return entry.names, errors.Join(err, entry.readErr)
}

func (f *fakeFS) List(path string) (folders, links []string, err error) {
	entry, err := f.at(path)
	if err == nil && !entry.Folder && !entry.Link {
		err = errNotAFolder
	}
	if err := errors.Join(err, entry.readErr); err != nil {
		return nil, nil, err
	}
	for at, entry := range f.entries {
		switch {
		case filepath.Dir(at) != filepath.Clean(path):
		case entry.Link:
			links = append(links, filepath.Base(at))
		case entry.Folder:
			folders = append(folders, filepath.Base(at))
		}
	}
	return folders, links, nil
}

func (f *fakeFS) ReadFile(path string) ([]byte, error) {
	f.read[filepath.Clean(path)] = true
	entry, err := f.follow(path)
	if err == nil && entry.Folder {
		err = errAFolder
	}
	return []byte(entry.content), errors.Join(err, entry.readErr)
}

func (f *fakeFS) SameFile(a, b string) (bool, error) {
	first, errA := f.at(a)
	second, errB := f.at(b)
	return first.ID == second.ID, errors.Join(errA, errB, first.sameErr, second.sameErr)
}

func TestFakeFS_FailsWhereTheSystemDoes(t *testing.T) {
	dir := t.TempDir()
	folder, file := filepath.Join(dir, "folder"), filepath.Join(dir, "file")
	folderAt(t, folder)
	filetest.Write(t, file, []byte("text"))
	f, _ := fakeHome(t)
	f.folder(folder)
	f.file(file, "text")

	for name, fails := range map[string]func(fsys FS, path string) error{
		"ReadFile": func(fsys FS, path string) error { _, err := fsys.ReadFile(path); return err },
		"Names":    func(fsys FS, path string) error { _, err := fsys.Names(path); return err },
		"List":     func(fsys FS, path string) error { _, _, err := fsys.List(path); return err },
	} {
		for _, path := range []string{folder, file, filepath.Join(dir, "none")} {
			want, got := fails(OSFS{}, path), fails(f, path)
			if (got == nil) != (want == nil) || errors.Is(got, fs.ErrNotExist) != errors.Is(want, fs.ErrNotExist) {
				t.Errorf("%s of %s: %v, but the system says %v", name, filepath.Base(path), got, want)
			}
		}
	}
}

// planFake is Plan on f, and has nothing to do with an error.
func planFake(t *testing.T, f *fakeFS, l Layout) Setup {
	t.Helper()
	setup, err := Plan(l, f, testNow)
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return setup
}

// about are the steps that make, move or remove one of the names in folder.
func about(steps []Step, folder string, names ...string) []Step {
	var found []Step
	for _, step := range steps {
		if filepath.Dir(step.Path) == folder && slices.Contains(names, filepath.Base(step.Path)) {
			found = append(found, step)
		}
	}
	return found
}
