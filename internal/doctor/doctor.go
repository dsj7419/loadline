// Package doctor checks a Loadline setup: the Claude Code it relies on, the
// ingest token, the wiring of each settings file, the installed binary, the
// server, and the feeds that reach the server. It only reads; fixing what it
// finds is install's job.
package doctor

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dsj7419/loadline/internal/batchfile"
	"github.com/dsj7419/loadline/internal/claudecli"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/forward"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/token"
	"github.com/dsj7419/loadline/internal/tracker"
	"github.com/dsj7419/loadline/internal/wire"
)

// Level is how a check came out.
type Level uint8

const (
	// OK means the check passed.
	OK Level = iota
	// Warn means Loadline works, but not as well as it could.
	Warn
	// Fail means something Loadline needs is missing or broken.
	Fail
)

var levelNames = [...]string{OK: "ok", Warn: "warn", Fail: "fail"}

// String returns ok, warn or fail, or Level(n) for a value outside them.
func (l Level) String() string {
	if int(l) < len(levelNames) {
		return levelNames[l]
	}
	return fmt.Sprintf("Level(%d)", l)
}

// Check is the outcome of one check.
type Check struct {
	Name   string
	Status Level
	// Detail says what was found and, when it is not OK, what to do.
	Detail string
}

// Deps is the setup Run checks and the means to reach it. Shell,
// ClaudeVersion, CheckDataDir, Holder, ReplacesBinary, Getenv and IsFile must
// be set.
type Deps struct {
	// SettingsFiles are the Claude Code settings files Loadline should be
	// wired into.
	SettingsFiles []string
	// Home is the user's home directory, or "" when it is not known, and
	// OtherAccounts are the folders of the accounts that the config lists, but
	// for the default one in Home. Run looks at what these accounts share with
	// that one.
	Home          string
	OtherAccounts []string
	// Exe is the installed binary that the settings should run, with forward
	// slashes, as install.Options takes it.
	Exe string
	// Port is the port the settings should send telemetry to.
	Port int
	// PortGuessed says that the config could not be loaded, so that Port is
	// the default and the config may name another.
	PortGuessed bool
	// Shell reports the shell Claude Code runs the status line of a settings
	// file with.
	Shell func(settings []byte) install.Shell
	// Version is this loadline's own, which a server left running from
	// another install does not name.
	Version string
	// Client reaches the server. Run gives it the token from TokenFile and
	// its own, longer health probe.
	Client forward.Client
	// ClaudeVersion returns what `claude --version` prints.
	ClaudeVersion func(ctx context.Context) (string, error)
	// TokenFile holds the ingest token. Run never creates it.
	TokenFile string
	// DataDir holds the token, the installed binary, the spool and the
	// history.
	DataDir string
	// CheckDataDir reports, in a sentence that says what to do, what keeps
	// the data directory from being the user's alone, as datadir.Check does,
	// or "" when nothing does. A missing directory that install would make
	// is an error that matches fs.ErrNotExist; one it would refuse to make
	// is reported with why.
	CheckDataDir func(dir string) (string, error)
	// Holder returns the running server that the data directory's lock file
	// records as holding it, or false when it records none. It only reads.
	// Run asks it unless a server of Version answers on Port, and only of a
	// data directory that passed CheckDataDir: in one that lets others in,
	// the record may be theirs.
	Holder func() (serverlock.Holder, bool)
	// ReplacesBinary reports whether `loadline install`, run from this
	// loadline, would replace the binary at Exe. Install then hands over
	// whatever server it finds on Port. It only reads.
	ReplacesBinary func() bool
	// Getenv reads the environment Claude Code starts in, which each settings
	// file's env overrides, and IsFile reports whether a file exists. Run
	// looks with them for a git that PATH may lead Claude Code to from some
	// folders and not others.
	Getenv func(name string) string
	IsFile func(path string) bool
	// WorkDir is the folder the doctor runs in, against which it resolves
	// the entries of PATH that are not absolute.
	WorkDir string
	// Now reads the time. Nil means time.Now.
	Now func() time.Time
}

const (
	// maxDiag and maxSnapshot cap the answers read: a few hundred bytes of
	// diagnostics, and far more sessions than any machine runs.
	maxDiag     = 64 << 10
	maxSnapshot = 32 << 20
	// apiTimeout bounds reading the server's diagnostics and sessions.
	apiTimeout = 5 * time.Second
	// healthProbe bounds the server check. Nobody waits on the doctor the
	// way a session waits on a hook, so a busy server gets longer to answer
	// than the hook path's probe allows.
	healthProbe = 2 * time.Second
	// feedWindow is how recently each feed must have been heard from while
	// any session is active.
	feedWindow = 10 * time.Minute
	// shownChanges is how many pending changes a settings check names before
	// it only counts the rest.
	shownChanges = 3
	// missingToken stands in for the token when there is none to read. The
	// settings cannot hold the right one then, so planning with a stand-in
	// shows their token as out of date, which install fixes together with
	// the token file.
	missingToken = "missing"

	installHint    = "run loadline install"
	powerShellNote = "the PowerShell wrapper starts a PowerShell process on every status refresh, which is slower " +
		"than the Git Bash pipe form; installing Git for Windows and running loadline install again avoids it"
	// relativeGitNote takes a PATH entry that is not absolute.
	relativeGitNote = "PATH holds %s, which may lead to a git (from this folder it does); that means a different " +
		"folder in each session's working directory, so Claude Code's shell may differ from the one install chose; " +
		"set CLAUDE_CODE_GIT_BASH_PATH"
)

// minClaude is the oldest Claude Code that Loadline works with.
var minClaude = version{release: [3]int{2, 1, 300}}

// leadingVersion matches the version `claude --version` starts with, such as
// 2.1.330 in "2.1.330 (Claude Code)", with its pre-release label if any.
var leadingVersion = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Za-z.-]+))?`)

// Run runs every check and returns their outcomes in order: claude, the data
// directory, the token, each settings file, what the accounts share, the binary,
// the server and each feed. A failed check never keeps a later one from
// reporting. The feeds are read only from a server that answers as Loadline,
// since reading them takes the token.
func Run(ctx context.Context, d Deps) []Check {
	now := d.Now
	if now == nil {
		now = time.Now
	}
	token, tokenCheck := checkToken(d.TokenFile)
	dataDirCheck := checkDataDir(d.DataDir, d.CheckDataDir)
	checks := []Check{checkClaude(ctx, d.ClaudeVersion), dataDirCheck, tokenCheck}

	target := install.Options{Exe: d.Exe, Port: d.Port, Token: string(token)}
	if len(token) == 0 {
		target.Token = missingToken
	}
	for _, path := range d.SettingsFiles {
		checks = append(checks, checkSettings(path, target, d)...)
	}
	checks = append(checks, checkSharing(d)...)
	checks = append(checks, checkBinary(d.Exe))

	client := d.Client
	client.Token, client.HealthTimeout = token, healthProbe
	asking, answered := forward.NoteAnswer(ctx)
	running, healthy := client.ServerInfo(asking)
	if !healthy {
		// Whatever else answers on the port must not be sent the token.
		return append(checks, noServerCheck(d, client.BaseURL, answered(), recordedHolder(d, dataDirCheck)),
			Check{Name: "feeds", Status: Fail, Detail: "cannot be checked while the server is down"})
	}
	// Read before the server check is worded: what install does with a server
	// depends on whether that takes the token.
	feeds, took := []Check{{Name: "feeds", Status: Fail, Detail: "cannot be checked without the token file"}}, tokenUnknown
	if token != nil {
		feeds, took = checkFeeds(ctx, client, now(), d.TokenFile)
	}
	return append(append(checks, serverCheck(d, client.BaseURL, running, dataDirCheck, took)), feeds...)
}

func checkClaude(ctx context.Context, claudeVersion func(context.Context) (string, error)) Check {
	const name = "claude"
	out, err := claudeVersion(ctx)
	switch {
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, fs.ErrNotExist):
		return Check{Name: name, Status: Fail, Detail: "not found; install Claude Code, or set claudePath in the Loadline config"}
	case errors.Is(err, claudecli.ErrRelativeClaudePath), errors.Is(err, claudecli.ErrClaudeInWorkDir), errors.Is(err, claudecli.ErrFolderClaudePath), errors.Is(err, batchfile.ErrUnsafe):
		return Check{Name: name, Status: Fail, Detail: err.Error()}
	case err != nil:
		return Check{Name: name, Status: Fail, Detail: fmt.Sprintf("failed: %v", err)}
	}

	v, ok := parseVersion(out)
	if !ok {
		first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
		return Check{Name: name, Status: Fail, Detail: fmt.Sprintf("claude --version printed %q, which holds no version",
			strings.TrimSpace(first))}
	}
	if v.less(minClaude) {
		return Check{Name: name, Status: Fail, Detail: fmt.Sprintf("%s is older than %s; update Claude Code", v, minClaude)}
	}
	return Check{Name: name, Status: OK, Detail: v.String()}
}

// version is a major, minor and patch number, and the label of a
// pre-release, such as rc.1.
type version struct {
	release [3]int
	pre     string
}

func parseVersion(out string) (version, bool) {
	match := leadingVersion.FindStringSubmatch(strings.TrimSpace(out))
	if match == nil {
		return version{}, false
	}
	v := version{pre: match[4]}
	for i, part := range match[1:4] {
		n, err := strconv.Atoi(part)
		if err != nil {
			return version{}, false
		}
		v.release[i] = n
	}
	return v, true
}

// less reports whether v comes before than. A pre-release comes before the
// release it leads up to; two pre-releases of one release are not ordered,
// as the minimum Loadline compares with is a release.
func (v version) less(than version) bool {
	if c := slices.Compare(v.release[:], than.release[:]); c != 0 {
		return c < 0
	}
	return v.pre != "" && than.pre == ""
}

func (v version) String() string {
	text := fmt.Sprintf("%d.%d.%d", v.release[0], v.release[1], v.release[2])
	if v.pre != "" {
		text += "-" + v.pre
	}
	return text
}

// checkDataDir fails unless the data directory is the user's alone: anyone
// else who can get into it can read the token, and anyone who can move it
// aside can replace the binary every hook runs.
func checkDataDir(dir string, check func(string) (string, error)) Check {
	const name = "data directory"
	problem, err := check(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Check{Name: name, Status: Fail, Detail: dir + " does not exist; " + installHint}
	case err != nil:
		return Check{Name: name, Status: Fail, Detail: err.Error()}
	case problem != "":
		return Check{Name: name, Status: Fail, Detail: problem}
	}
	return Check{Name: name, Status: OK, Detail: dir}
}

// checkToken returns the ingest token, or nil when it cannot be read.
func checkToken(path string) ([]byte, Check) {
	const name = "token"
	tok, err := token.Read(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, Check{Name: name, Status: Fail, Detail: path + " does not exist; " + installHint}
	case err != nil:
		return nil, Check{Name: name, Status: Fail, Detail: err.Error()}
	}
	return tok, Check{Name: name, Status: OK, Detail: path}
}

// checkSettings reports whether the settings file at path is wired to
// target as install would wire it, warns when its status line runs through
// the PowerShell wrapper or may run under a shell install did not quote it
// for, and warns where the copy of the token it holds may leak.
func checkSettings(path string, target install.Options, d Deps) []Check {
	name := "settings " + path
	settings, err := os.ReadFile(filepath.Clean(path))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return []Check{{Name: name, Status: Fail, Detail: "not wired: the file does not exist; " + installHint}}
	case err != nil:
		return []Check{{Name: name, Status: Fail, Detail: err.Error()}}
	}

	target.Shell = d.Shell(settings)
	wired := wiring(name, settings, target)
	checks := []Check{wired}
	if install.UsesPowerShellWrapper(settings, target.Exe) {
		checks = append(checks, Check{Name: "status line " + path, Status: Warn, Detail: powerShellNote})
	}
	checks = append(checks, relativeGit(path, settings, d)...)
	checks = append(checks, symlinked(path)...)
	if wired.Status != Fail {
		// Installing again would not edit the file, so would not narrow its
		// mode either.
		checks = append(checks, openToOthers(path)...)
	}
	return checks
}

// relativeGit warns, on Windows, of each PATH entry that is not absolute and
// leads to a git from the folder the doctor runs in, ahead of the first
// absolute one that does. Claude Code resolves such an entry against each
// session's own working directory, so it may find a different Git Bash in
// each session, or none, whatever install chose for the status line of the
// settings at path. Claude Code reaches PATH only when it finds no Git Bash
// before it, as install's own rule does.
func relativeGit(path string, settings []byte, d Deps) []Check {
	if runtime.GOOS != "windows" {
		return nil
	}
	getenv := install.SettingsEnv(settings, d.Getenv)
	if install.GitBashBeforePath(getenv, d.IsFile) {
		return nil
	}
	var checks []Check
	for _, entry := range install.RelativeGitEntries(getenv, d.IsFile, d.WorkDir) {
		checks = append(checks, Check{Name: "status line " + path, Status: Warn, Detail: fmt.Sprintf(relativeGitNote, entry)})
	}
	return checks
}

// symlinked warns when the settings file at path, the config dir that holds
// it, or a folder above that, such as a home folder, is a link, a symbolic
// link or on Windows a junction too: install writes the ingest token into
// the file it ends up in, which may sit in a dotfiles repository that its
// owner publishes. It names the first link it finds, the nearest to the
// file. The folders straight under the root are left out (ancestorsToCheck):
// their links, such as the one macOS keeps from /var to /private/var, are the
// system's own layout and leave the file where its owner put it.
func symlinked(path string) []Check {
	name := "token in " + path
	if isLink(path) {
		target, err := fsperm.FinalPath(path)
		if err != nil {
			return []Check{{Name: name, Status: Warn, Detail: brokenFileLink(path, err)}}
		}
		return []Check{{
			Name:   name,
			Status: Warn,
			Detail: "the file is a symlink to " + target + ", so install writes the ingest token there; " +
				"keep that file out of any repository you share",
		}}
	}
	path = filepath.Clean(path)
	dir := filepath.Dir(path)
	if isLink(dir) {
		return linkedFolder(name, "its folder "+dir, dir, filepath.Base(path))
	}
	for _, folder := range ancestorsToCheck(path) {
		if isLink(folder) {
			// ancestorsToCheck gives each folder as the clean path begins, so
			// the rest of the path is the file's below the folder.
			return linkedFolder(name, "the folder "+folder+" above it", folder, strings.TrimPrefix(path, folder))
		}
	}
	return nil
}

// brokenFileLink says that the settings file at path is a link the system
// cannot follow, for the reason err gives. It names where the link points,
// as the link holds it, when that can be read, and gives only the root cause
// of err: the context around it names path, which the check's name holds.
func brokenFileLink(path string, err error) string {
	cause := err
	for next := errors.Unwrap(cause); next != nil; next = errors.Unwrap(cause) {
		cause = next
	}
	target, readErr := os.Readlink(path)
	if readErr != nil {
		return "the file is a symlink that cannot be followed: " + cause.Error()
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(path), target)
	}
	return "the file is a symlink to " + target + ", which cannot be followed: " + cause.Error()
}

// linkedFolder warns, as check name, that folder, which holds the settings
// file at rel below it, is a link, and names where install therefore writes
// the token. called is what the warning calls the folder.
func linkedFolder(name, called, folder, rel string) []Check {
	target, err := os.Readlink(folder)
	if err != nil {
		return []Check{{Name: name, Status: Warn, Detail: called + " is a link that cannot be followed: " + err.Error()}}
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(filepath.Dir(folder), target)
	}
	return []Check{{
		Name:   name,
		Status: Warn,
		Detail: called + " is a link to " + target + ", so install writes the ingest token into " +
			filepath.Join(target, rel) + "; keep that folder out of any repository you share",
	}}
}

// isLink reports whether path itself is a link that stands for another path,
// which the doctor can name. A cloud file or a deduplicated file is a reparse
// point, but no link: it is where its name says.
func isLink(path string) bool {
	link, err := fsperm.IsNameSurrogate(path)
	return err == nil && link
}

// ancestorsToCheck returns the folders above the config folder that holds
// the settings file at settings, nearest first. It stops short of the
// folders straight under the root of the volume, and of the root itself:
// C:\Users\x\.claude\settings.json gives C:\Users\x alone, and
// /home/x/dots/.claude/settings.json gives /home/x/dots and /home/x. It
// reads nothing from the disk.
func ancestorsToCheck(settings string) []string {
	var ancestors []string
	for folder := filepath.Dir(filepath.Dir(settings)); ; folder = filepath.Dir(folder) {
		parent := filepath.Dir(folder)
		if parent == folder || filepath.Dir(parent) == parent {
			return ancestors
		}
		ancestors = append(ancestors, folder)
	}
}

// openToOthers warns, outside Windows, when the mode of the settings file at
// path lets group or others in. Install takes those permissions off the
// file it writes, but Claude Code rewrites the file when a setting changes,
// with a mode of its own choosing. On Windows the file takes the access of
// the folder it is in.
func openToOthers(path string) []Check {
	if runtime.GOOS == "windows" {
		return nil
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	mode := info.Mode().Perm()
	var who string
	switch group, others := mode&0o070 != 0, mode&0o007 != 0; {
	case group && others:
		who = "group and others"
	case group:
		who = "group"
	case others:
		who = "others"
	default:
		return nil
	}
	return []Check{{
		Name:   "token in " + path,
		Status: Warn,
		Detail: fmt.Sprintf("its mode %#o lets %s in, and it holds the ingest token; a rewrite by Claude Code can leave it so; "+
			"run chmod go-rwx %s, then loadline token rotate with the same --config-dir flags as install, "+
			"since whoever it let in may have read the token", mode, who, path),
	}}
}

// wiring turns what install would do to settings into their check: settings
// that install would not edit are wired. Settings that are not say which
// other binary their hooks run, if any, and keep install's warnings, which
// installing again does not clear.
func wiring(name string, settings []byte, target install.Options) Check {
	_, changes, warnings, err := install.Plan(settings, target)
	switch {
	case err != nil:
		return Check{Name: name, Status: Fail, Detail: err.Error()}
	case install.HasEdits(changes):
		parts := []string{"install would change " + pending(changes), installHint}
		others := slices.DeleteFunc(install.HookExes(settings), func(exe string) bool { return exe == target.Exe })
		if len(others) > 0 {
			parts = slices.Insert(parts, 0, "its hooks run "+strings.Join(others, " and ")+" instead of "+target.Exe)
		}
		if len(warnings) > 0 {
			parts = append(parts, "also, "+strings.Join(warnings, "; "))
		}
		return Check{Name: name, Status: Fail, Detail: "not wired: " + strings.Join(parts, "; ")}
	case len(warnings) > 0:
		return Check{Name: name, Status: Warn, Detail: "wired, but " + strings.Join(warnings, "; ")}
	default:
		return Check{Name: name, Status: OK, Detail: "wired"}
	}
}

// pending names the values the changes edit, the first few by path.
func pending(changes []install.Change) string {
	var paths []string
	for _, c := range changes {
		if c.Action != install.ActionSkip {
			paths = append(paths, c.Path)
		}
	}
	if len(paths) <= shownChanges {
		return strings.Join(paths, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(paths[:shownChanges], ", "), len(paths)-shownChanges)
}

func checkBinary(exe string) Check {
	const name = "binary"
	path := filepath.FromSlash(exe)
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Check{Name: name, Status: Fail, Detail: path + " does not exist; " + installHint}
	case err != nil:
		return Check{Name: name, Status: Fail, Detail: err.Error()}
	case !info.Mode().IsRegular():
		return Check{Name: name, Status: Fail, Detail: path + " is not a file; " + installHint}
	}
	return Check{Name: name, Status: OK, Detail: path}
}

// serverCheck is the server check when a server that says running of itself
// answers at url, and did with the installation's token what took says. A
// demo there shows no session, and keeps the port from the server. A server
// of another version than this loadline's runs on from another install's
// binary, and the check says whether install hands it over (installAdvice).
// While the data directory fails its check, the record there is not read, and
// what install will do cannot be told.
func serverCheck(d Deps, url string, running forward.Info, dataDir Check, took tokenAnswer) Check {
	const name = "server"
	if !running.Demo && running.Version == d.Version {
		return Check{Name: name, Status: OK, Detail: "running at " + url}
	}
	found := fmt.Sprintf("running at %s, on %s, not this loadline's %s: ", url, forward.ShownVersion(running.Version), d.Version)
	if running.Demo {
		found = "a demo answers at " + url + ", so no server can start there: "
	}
	holder := recordedHolder(d, dataDir)
	var advice string
	switch {
	case took == tokenRefused:
		advice = "loadline install and loadline stop leave it running, as it holds a different token than this installation's: " +
			"end its process if it is yours, " + afterRefusal(holder, d.Port)
	case running.Demo:
		advice = afterStop("run loadline stop", holder, d.Port, "the server")
	case dataDir.Status != OK:
		advice = "fix the data directory first, then run loadline doctor again"
	default:
		advice = installAdvice(d, running, holder, took)
	}
	return Check{Name: name, Status: Warn, Detail: found + advice}
}

// otherPortHint is the way out when what has the configured port cannot make
// way for the server.
const otherPortHint = "set another port in the config, then run loadline install again"

// afterRefusal says what else to do about a server on port that refuses the
// token, while holder, if known, holds the data directory. When that is the
// server itself, no other starts on another port either while it runs. The
// check does not name its process, as install does: a record that outlived
// its server may name another program's.
func afterRefusal(holder *serverlock.Holder, port int) string {
	if holder != nil && holder.Port == port {
		return "then run loadline install again"
	}
	return "or " + otherPortHint + endServePort(holder, port)
}

// endServePort goes on to say what ends holder when it was started with serve
// --port on another port than port, and is "" when it was not: no other server
// starts while it runs, on whatever port, and install leaves it running.
func endServePort(holder *serverlock.Holder, port int) string {
	if holder == nil || !holder.PortGiven || holder.Port == port {
		return ""
	}
	return "; " + makeWay(holder, port)
}

// installAdvice says what install does with the server on the configured port
// that says running of itself, one of another version, while holder, if known,
// holds the data directory. It goes by install's own rule: install takes on
// none while the holder serves another port, any once it replaces the binary,
// and else the one that is the holder, if it names a version that Loadline
// could have. The last can be asked to stop, as every server that records
// itself can, so with the token taken it is handed over. Of the others that
// is not certain: a server of 0.1.0 cannot be asked.
func installAdvice(d Deps, running forward.Info, holder *serverlock.Holder, took tokenAnswer) string {
	elsewhere := holder != nil && holder.Port != d.Port
	recorded := holder != nil && !elsewhere && forward.VersionForm(running.Version)
	switch {
	case recorded && took == tokenTaken:
		return "run loadline install to hand the server over"
	case recorded, !elsewhere && d.ReplacesBinary():
		return "run loadline install, which hands the server over or says what to do instead"
	}
	return "loadline install leaves it running, as it may be a demo, or belong to another installation; to replace it, " +
		afterStop("run loadline stop, which stops it or says how to end it", holder, d.Port, "the new one") +
		"; if stop says that it belongs to another installation, " + otherPortHint
}

// afterStop says, after stop, which says to stop what has port, what then
// starts there: a session starts next, unless a server elsewhere holds the
// data directory.
func afterStop(stop string, holder *serverlock.Holder, port int, next string) string {
	if way := makeWay(holder, port); way != "" {
		return stop + "; " + way
	}
	return stop + ", and a running session starts " + next
}

// recordedHolder returns the server that holds the data directory, or nil
// when none is known to.
func recordedHolder(d Deps, dataDir Check) *serverlock.Holder {
	if dataDir.Status != OK {
		return nil
	}
	holder, runs := d.Holder()
	if !runs {
		return nil
	}
	return &holder
}

// heldElsewhere says that holder holds the data directory from another port
// than port, which keeps any other server from starting, and how it got that
// port, or is "" when that is not so.
func heldElsewhere(holder *serverlock.Holder, port int) string {
	if holder == nil || holder.Port == port {
		return ""
	}
	origin := "from before the port changed"
	if holder.PortGiven {
		origin = "started with serve --port"
	}
	return fmt.Sprintf("the server on port %d, %s, holds the data directory", holder.Port, origin)
}

// makeWay says what makes way for a server on port while holder serves
// another, and is "" when it does not. Install moves a server that a port
// change left behind, unless that refuses the token, but not one that was
// given its port.
func makeWay(holder *serverlock.Holder, port int) string {
	held := heldElsewhere(holder, port)
	switch {
	case held == "":
		return ""
	case holder.PortGiven:
		return held + fmt.Sprintf(", so none starts on port %d while it runs: run loadline stop --port %d", port, holder.Port)
	default:
		return held + fmt.Sprintf(": run loadline install, which moves it to port %d or says what to do instead", port)
	}
}

// noServerCheck is the server check when nothing answers as Loadline at url,
// on d.Port, while holder, if known, holds the data directory. otherProgram
// says that something else answers there: no session then starts a server on
// that port, and install moves none to it.
func noServerCheck(d Deps, url string, otherProgram bool, holder *serverlock.Holder) Check {
	why := cmp.Or(makeWay(holder, d.Port), "the next Claude Code session starts it, or run loadline serve")
	switch {
	case otherProgram && d.PortGuessed:
		why = fmt.Sprintf("another program has the default port %d, and the config, which cannot be read, may name another: "+
			"fix the config first, then run loadline doctor again", d.Port)
	case otherProgram:
		why = fmt.Sprintf("another program has the configured port %d, so no server can start there", d.Port)
		if held := heldElsewhere(holder, d.Port); held != "" && !holder.PortGiven {
			why += ", and " + held
		}
		why += ": stop that program or " + otherPortHint + endServePort(holder, d.Port)
	}
	return Check{Name: "server", Status: Fail, Detail: "no Loadline server answers at " + url + "; " + why}
}

// diag is the part of the server's diagnostics the feed checks read: when
// each feed last delivered something, null for never.
type diag struct {
	Feeds struct {
		Hook   tracker.Timestamp `json:"hook"`
		Status tracker.Timestamp `json:"status"`
		OTLP   tracker.Timestamp `json:"otlp"`
		Poll   tracker.Timestamp `json:"poll"`
	} `json:"feeds"`
}

// snapshot is the part of the server's snapshot that tells whether any
// session is active.
type snapshot struct {
	Sessions []session `json:"sessions"`
}

type session struct {
	State domain.State `json:"state"`
}

// active reports whether the session sends events as it goes: it is
// starting, working or compacting. A session that waits, for the user or for
// nothing, may stay quiet for as long as it waits.
func (s session) active() bool {
	switch s.State {
	case domain.StateStarting, domain.StateWorking, domain.StateCompacting:
		return true
	default:
		return false
	}
}

// tokenAnswer is what a server made of the installation's token.
type tokenAnswer int

const (
	// tokenUnknown: the server was not sent it, or gave no clear answer.
	tokenUnknown tokenAnswer = iota
	tokenTaken
	// tokenRefused: the server holds another, and refuses a request to stop
	// as well.
	tokenRefused
)

// checkFeeds reads the server's state and judges its feeds. It also returns
// what the server made of the token.
func checkFeeds(ctx context.Context, client forward.Client, now time.Time, tokenFile string) ([]Check, tokenAnswer) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	d, err := getJSON[diag](ctx, client, wire.DiagPath, maxDiag)
	switch {
	case refusedToken(err):
		return []Check{unreadable("diagnostics", err, tokenFile)}, tokenRefused
	case err != nil:
		return []Check{unreadable("diagnostics", err, tokenFile)}, tokenUnknown
	}
	s, err := getJSON[snapshot](ctx, client, wire.SnapshotPath, maxSnapshot)
	if err != nil {
		return []Check{unreadable("sessions", err, tokenFile)}, tokenTaken
	}

	active := slices.ContainsFunc(s.Sessions, session.active)
	return []Check{
		feedCheck("hook feed", time.Time(d.Feeds.Hook), now, active),
		feedCheck("status line feed", time.Time(d.Feeds.Status), now, active),
		feedCheck("OpenTelemetry feed", time.Time(d.Feeds.OTLP), now, active),
		feedCheck("poll feed", time.Time(d.Feeds.Poll), now, active),
	}, tokenTaken
}

// refusedToken reports whether err is a server's refusal of the token.
func refusedToken(err error) bool {
	refused, ok := errors.AsType[*forward.StatusError](err)
	return ok && refused.Code == http.StatusUnauthorized
}

// unreadable is the feed check when the server would not give the doctor
// the state it reads. A server that refuses the token in tokenFile holds
// another one, most likely because it started before the file was replaced.
func unreadable(what string, err error, tokenFile string) Check {
	if refusedToken(err) {
		return Check{
			Name:   "feeds",
			Status: Fail,
			Detail: "cannot be checked: the server holds a different token than " + tokenFile + "; restart it",
		}
	}
	return Check{Name: "feeds", Status: Fail, Detail: "cannot read the server's " + what + ": " + err.Error()}
}

// feedCheck judges a feed last heard from at, the zero time for never. A
// feed may well go quiet while no session is active.
func feedCheck(name string, at, now time.Time, active bool) Check {
	age := max(now.Sub(at), 0)
	seen := "last seen " + age.Round(time.Second).String() + " ago"
	switch {
	case !at.IsZero() && age <= feedWindow:
		return Check{Name: name, Status: OK, Detail: seen}
	case !active:
		return Check{Name: name, Status: OK, Detail: "no active sessions"}
	case at.IsZero():
		return Check{Name: name, Status: Warn, Detail: "not seen since the server started, while sessions are active"}
	default:
		return Check{Name: name, Status: Warn, Detail: seen + ", while sessions are active"}
	}
}

func getJSON[T any](ctx context.Context, client forward.Client, path string, limit int64) (T, error) {
	var v T
	body, err := client.Get(ctx, path, limit)
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return v, fmt.Errorf("decode %s: %w", path, err)
	}
	return v, nil
}
