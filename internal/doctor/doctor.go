// Package doctor checks a Loadline setup: the Claude Code it relies on, the
// ingest token, the wiring of each settings file, the installed binary, the
// server, and the feeds that reach the server. It only reads; fixing what it
// finds is install's job.
package doctor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/install"
	"github.com/dsj7419/loadline/internal/pathkey"
	"github.com/dsj7419/loadline/internal/rootcause"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/serverclient"
	"github.com/dsj7419/loadline/internal/serverctl"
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
	Shell func(settings []byte) claudeshell.Shell
	// Version is this loadline's own, which a server left running from
	// another install does not name.
	Version string
	// Client reaches the server. Run gives it the token from TokenFile and
	// its own, longer health probe.
	Client serverclient.Client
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
	// whatever server it finds on Port. It only reads, and fails when the two
	// cannot be compared.
	ReplacesBinary func() (bool, error)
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
	// feedWindow is how recently each feed must have been heard from while
	// any session is active.
	feedWindow = 10 * time.Minute
	// shownChanges is how many pending changes a settings check names before
	// it only counts the rest.
	shownChanges = 3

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
		target.Token = install.TokenPlaceholder
	}
	for _, path := range d.SettingsFiles {
		checks = append(checks, checkSettings(path, target, d)...)
	}
	checks = append(checks, checkSharing(d)...)
	checks = append(checks, checkBinary(d))

	client := d.Client
	client.Token, client.HealthTimeout = token, serverclient.PatientTimeout
	asking, answered := serverclient.NoteAnswer(ctx)
	running, healthy := client.ServerInfo(asking)
	if !healthy {
		// Whatever else answers on the port must not be sent the token.
		return append(checks, noServerCheck(d, client.BaseURL, answered(), recordedHolder(d, dataDirCheck)),
			Check{Name: "feeds", Status: Fail, Detail: "cannot be checked while the server is down"})
	}
	// Read before the server check is worded: what install does with a server
	// depends on whether that takes the token.
	feeds, took := []Check{{Name: "feeds", Status: Fail, Detail: "cannot be checked without the token file"}}, serverctl.TokenUnknown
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
		missing := "the file does not exist; "
		if target, linkErr := os.Readlink(path); linkErr == nil {
			// Install refuses such a link, so the link has to be put right first.
			missing = "the file is a link that leads nowhere (it points to " + target + "); bring that file back or remove the link, then "
		}
		return []Check{{Name: name, Status: Fail, Detail: "not wired: " + missing + installHint}}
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
	getenv := claudeshell.SettingsEnv(settings, d.Getenv)
	if claudeshell.GitBashBeforePath(getenv, d.IsFile) {
		return nil
	}
	var checks []Check
	for _, entry := range claudeshell.RelativeGitEntries(getenv, d.IsFile, d.WorkDir) {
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
		target, err := leadsTo(path)
		if err != nil {
			return []Check{{Name: name, Status: Warn, Detail: "the file is a symlink, but " + err.Error()}}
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

// finalPath is fspath.FinalPath. Tests replace it: a volume without a drive
// letter, or one mounted in a folder, takes an administrator to make.
var finalPath = fspath.FinalPath

// leadsTo returns where link leads: the path the system has for it, or else
// what the link holds. The settings file has been read through link, so where
// neither can be had, the error must not call the link broken.
func leadsTo(link string) (string, error) {
	target, err := finalPath(link)
	if err == nil && pathkey.Key(target) != pathkey.Key(link) {
		return target, nil
	}
	// Windows has no other path for a volume without a drive letter, or for one
	// mounted in link itself. A relative target is then given as the link holds
	// it: joined to the link's folder by name, it could be a wrong path.
	if held, readErr := os.Readlink(link); readErr == nil {
		return held, nil
	}
	if err != nil {
		return "", fmt.Errorf("where it leads cannot be told: %w", rootcause.Of(err))
	}
	return target, nil
}

// linkedFolder warns, as check name, that folder, which holds the settings
// file at rel below it, is a link, and names where install therefore writes
// the token. called is what the warning calls the folder.
func linkedFolder(name, called, folder, rel string) []Check {
	target, err := leadsTo(folder)
	if err != nil {
		return []Check{{Name: name, Status: Warn, Detail: called + " is a link, but " + err.Error()}}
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
	link, err := fspath.IsNameSurrogate(path)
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

func checkBinary(d Deps) Check {
	const name = "binary"
	path := filepath.FromSlash(d.Exe)
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return Check{Name: name, Status: Fail, Detail: path + " does not exist; " + installHint}
	case err != nil:
		return Check{Name: name, Status: Fail, Detail: err.Error()}
	case !info.Mode().IsRegular():
		return Check{Name: name, Status: Fail, Detail: path + " is not a file; " + installHint}
	case !selfinstall.Executable(info.Mode()):
		return Check{Name: name, Status: Fail, Detail: path + " is not executable; " + installHint}
	}
	switch another, err := d.ReplacesBinary(); {
	case err != nil:
		return Check{Name: name, Status: Warn, Detail: fmt.Sprintf("cannot be compared with this loadline: %v", err)}
	case another:
		// The installed one can be the newer of the two, so the line says what
		// install would put there.
		return Check{Name: name, Status: Warn, Detail: path + " is another version than this loadline; loadline install replaces it with this one, " + d.Version}
	}
	return Check{Name: name, Status: OK, Detail: path}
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

// checkFeeds reads the server's state and judges its feeds. It also returns
// what the server made of the token.
func checkFeeds(ctx context.Context, client serverclient.Client, now time.Time, tokenFile string) ([]Check, serverctl.TokenAnswer) {
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	d, err := getJSON[diag](ctx, client, wire.DiagPath, maxDiag)
	if err != nil {
		return []Check{unreadable("diagnostics", err, tokenFile)}, serverctl.TokenAnswerOf(err)
	}
	s, err := getJSON[snapshot](ctx, client, wire.SnapshotPath, maxSnapshot)
	if err != nil {
		return []Check{unreadable("sessions", err, tokenFile)}, serverctl.TokenTaken
	}

	active := slices.ContainsFunc(s.Sessions, session.active)
	return []Check{
		feedCheck("hook feed", time.Time(d.Feeds.Hook), now, active),
		feedCheck("status line feed", time.Time(d.Feeds.Status), now, active),
		feedCheck("OpenTelemetry feed", time.Time(d.Feeds.OTLP), now, active),
		feedCheck("poll feed", time.Time(d.Feeds.Poll), now, active),
	}, serverctl.TokenTaken
}

// unreadable is the feed check when the server would not give the doctor
// the state it reads. A server that refuses the token in tokenFile holds
// another one, most likely because it started before the file was replaced.
func unreadable(what string, err error, tokenFile string) Check {
	if serverctl.TokenAnswerOf(err) == serverctl.TokenRefused {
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

func getJSON[T any](ctx context.Context, client serverclient.Client, path string, limit int64) (T, error) {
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
