package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/cli/daemontest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/server/servertest"
)

// driveRoot returns a folder that lets every signed-in user modify what is
// below it, as the root of a second drive does, and that the check of the data
// directory trusts, with every folder above it, as nobody else can move a drive
// root.
func driveRoot(t *testing.T) string {
	t.Helper()
	root := fspermtest.PermissiveDir(t)
	t.Cleanup(cli.TrustFoldersFrom(root))
	return root
}

// sharedHome points LOADLINE_HOME at a directory directly in a driveRoot,
// and returns it. The directory holds only a config, which names a free
// port and a claude that is not there, and passes on what the drive root
// passes down to it.
func sharedHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(driveRoot(t), "loadline")
	t.Setenv("LOADLINE_HOME", home)
	writeAll(t, map[string]string{
		filepath.Join(home, "config.json"): fmt.Sprintf(`{"port":%d,"claudePath":%q}`, porttest.Free(t), filepath.Join(home, "no-claude")),
	})
	return home
}

func writeAll(t *testing.T, files map[string]string) {
	t.Helper()
	for path, contents := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func assertOnlyTheUser(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if others := fspermtest.Others(t, path, fspermtest.Any); len(others) > 0 {
			t.Errorf("%s admits %s, want only the user, SYSTEM and Administrators", path, strings.Join(others, ", "))
		}
	}
}

// An earlier Loadline left its data directory as the folder above it passed
// it down; installing again makes it, and all it holds, private.
func TestInstall_MakesTheDataDirPrivate(t *testing.T) {
	home := sharedHome(t)
	earlier := map[string]string{
		filepath.Join(home, "token"):        knownToken,
		filepath.Join(home, "loadline.log"): "loadline started",
		filepath.Join(home, "loadline.db"):  "history",
	}
	writeAll(t, earlier)
	// A waiting event in the exposed spool is dropped when install makes the
	// spool anew; its own test covers the drop. Here it only makes the spool
	// exist so the remade, empty spool can be checked private.
	writeAll(t, map[string]string{filepath.Join(home, "spool", "1-0000000a.json"): `{}`})
	dir := t.TempDir()

	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}

	exe := filepath.FromSlash(installedExe(home))
	paths := []string{home, filepath.Join(home, "spool"), filepath.Dir(exe), exe}
	for path := range earlier {
		paths = append(paths, path)
	}
	assertOnlyTheUser(t, paths...)
}

// A spool that others could write to, holding only waiting events, is made
// anew when install secures the data directory, which drops those events,
// since a file name does not show who wrote one. Install says how many it
// dropped, and the spool is left new, empty and private.
func TestInstall_RemakesASpoolOthersCouldWriteToAndReportsTheDroppedEvents(t *testing.T) {
	home := sharedHome(t)
	writeAll(t, map[string]string{
		filepath.Join(home, "token"):                     knownToken,
		filepath.Join(home, "spool", "1-0000000a.json"):  `{}`,
		filepath.Join(home, "spool", "2-0000000b.json"):  `{}`,
		filepath.Join(home, "spool", "30-000000cd.json"): `{}`,
	})
	dir := t.TempDir()

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	if want := "3 waiting hook events were dropped"; !strings.Contains(got.stdout, want) {
		t.Errorf("install stdout:\n%s\nwant it to report %q", got.stdout, want)
	}
	spool := filepath.Join(home, "spool")
	if left, err := os.ReadDir(spool); err != nil || len(left) > 0 {
		t.Errorf("%s holds %v, %v after install, want the spool made anew and empty", spool, left, err)
	}
	assertOnlyTheUser(t, spool)
}

// Install goes through the data directory by name, so it has made the spool
// anew before it comes to a folder in the token's place, which it refuses
// since it may not list it.
func TestInstall_ReportsTheDroppedEventsWhenItThenRefusesTheDataDir(t *testing.T) {
	home := sharedHome(t)
	writeAll(t, map[string]string{filepath.Join(home, "spool", "1-0000000a.json"): `{}`})
	folder := filepath.Join(home, "token")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	keepFromTheUser(t, folder)

	got := run(t, "install", "--config-dir", t.TempDir(), "--yes")

	if refusal := "loadline: " + folder + " lets other users of the computer write to it"; got.code != 1 || !strings.HasPrefix(got.stderr, refusal) {
		t.Errorf("install = %d, stderr %q; want 1 and %q", got.code, got.stderr, refusal)
	}
	want := "Note: other users of the computer could write to the spool, so it was made anew and 1 waiting hook event was dropped.\n"
	if got.stdout != want {
		t.Errorf("install stdout:\n%s\nwant only %q", got.stdout, want)
	}
}

// The doctor tells a user whose data directory admits others to install
// again, which must then fix it even with nothing else to change.
func TestInstall_WithNothingElseToChangeMakesTheDataDirPrivate(t *testing.T) {
	home := sharedHome(t)
	dir := t.TempDir()
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	fspermtest.Permissive(t, home)

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 0 || !strings.Contains(got.stdout, "Already installed.") {
		t.Fatalf("install again = %d, stdout %q, stderr %q; want 0 and Already installed.", got.code, got.stdout, got.stderr)
	}
	exe := filepath.FromSlash(installedExe(home))
	assertOnlyTheUser(t, home, filepath.Join(home, "token"), filepath.Dir(exe), exe)
}

func TestInstall_DryRunLeavesTheDataDirAlone(t *testing.T) {
	home := sharedHome(t)
	writeAll(t, map[string]string{filepath.Join(home, "token"): knownToken})
	dir := t.TempDir()
	dryRun := func(when string) {
		t.Helper()
		if got := run(t, "install", "--config-dir", dir, "--dry-run"); got.code != 0 {
			t.Fatalf("install --dry-run %s = %d, stderr %q", when, got.code, got.stderr)
		}
		if others := fspermtest.Others(t, home, fspermtest.Any); len(others) == 0 {
			t.Errorf("a dry run %s made %s private, want it to write nothing", when, home)
		}
	}

	dryRun("before the install")
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	fspermtest.Permissive(t, home)
	dryRun("with nothing else to change")
}

// Every server start makes the data directory private, before it writes
// the log and the history there.
func TestServe_MakesTheDataDirPrivate(t *testing.T) {
	f := newServeFixture(t)
	f.Platform.TrustFrom = fspermtest.PermissiveDir(t)
	data := filepath.Join(f.Platform.TrustFrom, "data")
	f.Paths = config.Paths{
		DataDir:    data,
		ConfigFile: f.Paths.ConfigFile,
		TokenFile:  filepath.Join(data, "token"),
		SpoolDir:   filepath.Join(data, "spool"),
		DBFile:     filepath.Join(data, "loadline.db"),
		ServerLock: filepath.Join(data, "server.lock"),
	}
	// The token is there already, so it is the server that makes the
	// directory private, not the token's creation.
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	filetest.Write(t, f.Paths.TokenFile, servertest.Token(1))

	f.Start()

	for _, path := range []string{data, f.Paths.TokenFile, f.Paths.DBFile, filepath.Join(data, "loadline.log")} {
		if others := fspermtest.Others(t, path, fspermtest.Any); len(others) > 0 {
			t.Errorf("%s admits %s, want only the user, SYSTEM and Administrators", path, strings.Join(others, ", "))
		}
	}
}

func TestDoctor_FailsWhileTheDataDirAdmitsOthers(t *testing.T) {
	home := sharedHome(t)

	got := run(t, "doctor", "--config-dir", t.TempDir())

	prefix := "✖ data directory: " + home + " is not private: its access list also admits "
	var line string
	for l := range strings.Lines(got.stdout) {
		if strings.HasPrefix(l, prefix) {
			line = l
		}
	}
	const rotateHint = "; run loadline install, then loadline token rotate with the same --config-dir flags as install, " +
		"since whoever it let in may have read the token\n"
	if got.code != 1 || !strings.Contains(line, fspermtest.AuthenticatedUsers(t)) || !strings.HasSuffix(line, rotateHint) {
		t.Errorf("doctor = %d, stdout:\n%s\nwant 1 and a line that starts %q, names %s and ends with the install and rotate hint",
			got.code, got.stdout, prefix, fspermtest.AuthenticatedUsers(t))
	}
}

// Another Loadline process writes a file in the data directory under a
// temporary name before it puts it in place. Begun once install made the
// data directory private, it has the list the data directory passes down,
// and doctor has nothing to report of it.
func TestDoctor_PassesOverAFileAnotherProcessIsWritingInTheDataDir(t *testing.T) {
	home := sharedHome(t)
	dir := t.TempDir()
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	writeAll(t, map[string]string{filepath.Join(home, ".token-1234"): knownToken})

	got := run(t, "doctor", "--config-dir", dir)

	if want := "✔ data directory: " + home + "\n"; !strings.Contains(got.stdout, want) {
		t.Errorf("doctor stdout:\n%s\nwant the line %q", got.stdout, want)
	}
}

// A folder between a drive root and the data directory, as D:\tools is above
// D:\tools\loadline, inherits the root's "Authenticated Users: Modify",
// which lets them move it aside and put a binary of their own at the path
// every hook runs. Install refuses before it shows or asks or writes
// anything, since nothing could be installed there.
func TestInstall_RefusesADataDirOthersCanMoveAside(t *testing.T) {
	tools := filepath.Join(driveRoot(t), "tools")
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatal(err)
	}
	home := dataDirApart(t, tools)
	dir := t.TempDir()

	got := runWithInput(t, "y\n", "install", "--config-dir", dir)

	if got.code != 1 || !strings.Contains(got.stderr, tools+" lets ") || !strings.Contains(got.stderr, "delete or rename it") ||
		!strings.Contains(got.stderr, "set LOADLINE_HOME to a folder in your user profile") {
		t.Errorf("install = %d, stderr %q; want 1 and %s named as a folder others can move aside", got.code, got.stderr, tools)
	}
	if got.stdout != "" {
		t.Errorf("install showed %q before refusing, want nothing shown or asked", got.stdout)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("install created %s although it refused it", home)
	}
	if names := filetest.Names(t, dir); len(names) != 0 {
		t.Errorf("install wrote %q to the config dir although it refused", names)
	}
}

func TestServe_RefusesADataDirOthersCanMoveAside(t *testing.T) {
	f := newServeFixture(t)
	f.Platform.TrustFrom = fspermtest.PermissiveDir(t)
	tools := filepath.Join(f.Platform.TrustFrom, "tools")
	if err := os.Mkdir(tools, 0o700); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(tools, "data")
	f.Paths = config.Paths{
		DataDir:    data,
		ConfigFile: f.Paths.ConfigFile,
		TokenFile:  filepath.Join(data, "token"),
		SpoolDir:   filepath.Join(data, "spool"),
		DBFile:     filepath.Join(data, "loadline.db"),
		ServerLock: filepath.Join(data, "server.lock"),
	}
	// Bounded, so that a server that wrongly starts gives way to the check.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	err := cli.Serve(ctx, f.Options())

	if err == nil || !strings.Contains(err.Error(), tools+" lets ") {
		t.Errorf("Serve: %v, want %s named as a folder others can move aside", err, tools)
	}
	// Not even the token: whoever moves the folder aside would have it.
	if _, err := os.Lstat(data); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused server left %s (%v), want nothing written in a folder it refused", data, err)
	}
}

func TestDoctor_ReportsADataDirOthersCanMoveAside(t *testing.T) {
	tools := filepath.Join(driveRoot(t), "tools")
	home := filepath.Join(tools, "loadline")
	writeAll(t, map[string]string{
		filepath.Join(home, "config.json"): fmt.Sprintf(`{"port":%d,"claudePath":%q}`, porttest.Free(t), filepath.Join(home, "no-claude")),
	})
	t.Setenv("LOADLINE_HOME", home)

	got := run(t, "doctor", "--config-dir", t.TempDir())

	want := "✖ data directory: " + tools + " lets "
	if got.code != 1 || !strings.Contains(got.stdout, want) || !strings.Contains(got.stdout, "replace the binary every hook runs") {
		t.Errorf("doctor = %d, stdout:\n%s\nwant 1 and a line that starts %q", got.code, got.stdout, want)
	}
}

// inPrivateRoot returns the path of a folder yet to be made in a private one,
// which the check of the data directory trusts, with every folder above it.
func inPrivateRoot(t *testing.T) string {
	t.Helper()
	root := pathtest.PrivateTop(t)
	t.Cleanup(cli.TrustFoldersFrom(root))
	return filepath.Join(root, "tools")
}

// homeAt points LOADLINE_HOME at home, made if it is missing. Its config keeps
// every command off the real port and the real claude.
func homeAt(t *testing.T, home string) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	writeConfigPort(t, home, porttest.Free(t))
	t.Setenv("LOADLINE_HOME", home)
}

// Whoever owns a folder above the data directory may move it aside.
func TestInstallServeAndDoctor_RefuseADataDirBelowAFolderWhoseOwnerTheUserMayNotRead(t *testing.T) {
	tools := inPrivateRoot(t)
	homeAt(t, filepath.Join(tools, "loadline"))
	fspermtest.WithholdOwner(t, tools)

	refusal := "the owner of " + tools + ", above the data directory, cannot be read (" + windows.ERROR_ACCESS_DENIED.Error() + "), " +
		"so Loadline cannot tell who may move the data directory aside: set LOADLINE_HOME to a folder of your own, " +
		"or have that folder's owner let you read its permissions"
	if got, want := assertRefusedByAll(t, refusal), "✖ data directory: "+refusal+"\n"; got != want {
		t.Errorf("all of them refuse it with\n%s\nwant\n%s", got, want)
	}
}

// Python's tempfile.mkdtemp lets in the owner of the folder it makes by OWNER
// RIGHTS, which names nobody besides the owner.
func TestDoctorInstallAndServe_TakeADataDirInAFolderMadeForItsOwner(t *testing.T) {
	for name, below := range map[string]string{"the folder itself": "", "a folder in it": "loadline"} {
		t.Run(name, func(t *testing.T) {
			made := inPrivateRoot(t)
			fspermtest.MkdirForItsOwner(t, made)
			home := filepath.Join(made, below)
			homeAt(t, home)
			ok := "✔ data directory: " + home + "\n"

			if got := dataDirectoryLine(run(t, "doctor", "--config-dir", t.TempDir()).stdout); got != ok {
				t.Errorf("doctor says %q, want %q", got, ok)
			}
			if got := run(t, "install", "--config-dir", t.TempDir(), "--yes"); got.code != 0 {
				t.Errorf("install = %d, stderr %q; want 0", got.code, got.stderr)
			}
			if got := dataDirectoryLine(run(t, "doctor", "--config-dir", t.TempDir()).stdout); got != ok {
				t.Errorf("doctor says %q once installed, want %q", got, ok)
			}
			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatal(err)
			}
			f := daemontest.New(t, cli.SealedPlatform, cli.Version)
			f.Paths = paths
			f.Start().Stop(t)
			assertOnlyTheUser(t, home)
		})
	}
}

// Doctor names who else the data directory lets in, and not its owner.
func TestDoctor_NamesWhoIsBesideTheOwnerOfTheDataDir(t *testing.T) {
	home := inPrivateRoot(t)
	homeAt(t, home)
	fspermtest.SetAccessList(t, home, fspermtest.ForItsOwner+"(A;OICI;FR;;;AU)")

	got := dataDirectoryLine(run(t, "doctor", "--config-dir", t.TempDir()).stdout)

	want := "✖ data directory: " + home + " is not private: its access list also admits " + fspermtest.AuthenticatedUsers(t) +
		"; run loadline install, then loadline token rotate with the same --config-dir flags as install, " +
		"since whoever it let in may have read the token\n"
	if got != want {
		t.Errorf("doctor says\n%s\nwant\n%s", got, want)
	}
}

// linkedHome points LOADLINE_HOME at a junction, in a private folder, to a
// folder made in what stands for the root of a second drive, which lets
// every signed-in user modify what it holds, and returns both.
func linkedHome(t *testing.T) (home, target string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "root")
	for _, dir := range []string{root, filepath.Join(root, "drive"), filepath.Join(root, "profile")} {
		if err := fsperm.MkdirAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(cli.TrustFoldersFrom(root))
	fspermtest.Grant(t, filepath.Join(root, "drive"), 0x1301bf, windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT|windows.INHERIT_ONLY)
	target = filepath.Join(root, "drive", "loadline-data")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(root, "profile", "loadline")
	fspermtest.Junction(t, home, target)
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, porttest.Free(t))
	return home, target
}

// Install would make the link private and leave the folder it leads to,
// which would hold the token and the binary, as open as it is. It refuses,
// saying where the link leads, and writes nothing.
func TestInstall_RefusesADataDirThatIsALink(t *testing.T) {
	home, target := linkedHome(t)
	dir := t.TempDir()

	got := run(t, "install", "--config-dir", dir, "--yes")

	if got.code != 1 || !strings.Contains(got.stderr, home+" is a link to "+target) {
		t.Errorf("install = %d, stderr %q; want 1 and %s refused as a link to %s", got.code, got.stderr, home, target)
	}
	for _, path := range []string{filepath.Join(target, "token"), filepath.Join(target, "bin"), filepath.Join(dir, "settings.json")} {
		if _, err := os.Stat(path); err == nil {
			t.Errorf("install wrote %s although it refused", path)
		}
	}
}

// A link is no folder others could move aside, which a demo lets pass: the
// demo refuses it too.
func TestServe_DemoRefusesADataDirThatIsALink(t *testing.T) {
	f := newServeFixture(t)
	target := filepath.Join(t.TempDir(), "real")
	if err := fsperm.MkdirAll(target); err != nil {
		t.Fatal(err)
	}
	// The token is there already, so it is the server's own check that
	// finds the link, not the token's creation.
	filetest.Write(t, filepath.Join(target, "token"), servertest.Token(1))
	data := filepath.Join(filepath.Dir(f.Paths.DataDir), "linked")
	fspermtest.Junction(t, data, target)
	f.Paths = config.Paths{
		DataDir:    data,
		ConfigFile: f.Paths.ConfigFile,
		TokenFile:  filepath.Join(data, "token"),
		SpoolDir:   filepath.Join(data, "spool"),
		DBFile:     filepath.Join(data, "loadline.db"),
		ServerLock: filepath.Join(data, "server.lock"),
	}
	o := f.Options()
	o.Demo = true
	// Bounded, so that a demo that wrongly starts gives way to the check.
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	err := cli.Serve(ctx, o)

	if err == nil || !strings.Contains(err.Error(), data+" is a link to "+target) {
		t.Errorf("demo Serve: %v, want %s refused as a link", err, data)
	}
}

// Doctor sends the user to install for a file of Loadline's that keeps
// them, or the hooks, out of it. Install puts the data directory right
// before it reads the token or the binary, so it gets that far.
func TestInstall_RepairsWhatKeepsTheUserOutOfLoadlinesFiles(t *testing.T) {
	for name, tt := range map[string]struct{ path, rights string }{
		"the spool, nobody may add a file": {"spool", "DC"},
		"the binary, nobody may run it":    {filepath.Join("bin", "loadline.exe"), "WP"},
		"the binary, nobody may read it":   {filepath.Join("bin", "loadline.exe"), "FR"},
		"the token, nobody may read it":    {"token", "FR"},
		"the config, nobody may read it":   {"config.json", "FR"},
	} {
		t.Run(name, func(t *testing.T) {
			home := sharedHome(t)
			dir := t.TempDir()
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
				t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
			}
			if err := os.MkdirAll(filepath.Join(home, "spool"), 0o700); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(home, tt.path)
			fspermtest.SetAccessList(t, path, "D:(D;;"+tt.rights+";;;WD)")
			// So that the temporary folder can be removed whatever install did.
			t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })

			again := run(t, "install", "--config-dir", dir, "--yes")

			if list := fspermtest.AccessList(t, path); again.code != 0 || list.Denies() {
				t.Errorf("install again = %d, stderr %q; %s is still %s", again.code, again.stderr, path, list)
			}
		})
	}
}

// keepFromTheUser denies everyone reading the file at path, until the test
// ends or something takes that off.
func keepFromTheUser(t *testing.T, path string) {
	t.Helper()
	fspermtest.SetAccessList(t, path, "D:(D;;FR;;;WD)")
	t.Cleanup(func() { _ = fsperm.ClearExplicit(path) })
}

// A dry run repairs nothing, so it cannot read the config that install will.
func TestInstall_DryRunSaysThatInstallRepairsTheConfig(t *testing.T) {
	for name, flags := range map[string][]string{
		"--dry-run":            {"--dry-run"},
		"--dry-run and --port": {"--dry-run", "--port", "9123"},
	} {
		t.Run(name, func(t *testing.T) {
			home := sharedHome(t)
			path := filepath.Join(home, "config.json")
			keepFromTheUser(t, path)
			_, denied := os.ReadFile(path)
			others := fspermtest.Others(t, home, fspermtest.Any)
			install := []string{"install", "--config-dir", t.TempDir()}

			got := run(t, append(install, flags...)...)

			want := fmt.Sprintf("loadline: read config %s: %v; loadline install puts this right first, or says what keeps you out\n", path, denied)
			if got.code != 1 || got.stderr != want || got.stdout != "" {
				t.Errorf("install %s = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", name, got.code, got.stdout, got.stderr, want)
			}
			if now := fspermtest.Others(t, home, fspermtest.Any); !slices.Equal(now, others) {
				t.Errorf("the data directory admits %q, want it as it was: %q", now, others)
			}
			if again := run(t, append(install, "--yes")...); again.code != 0 {
				t.Errorf("install = %d, stderr %q; want it to put the config right", again.code, again.stderr)
			}
		})
	}
}

// A denial on the data directory that Loadline cannot take off is passed down
// to the config in it, too. Install refuses that directory whatever the config
// holds, so a dry run must not say that install puts the config right.
func TestInstall_RefusesADataDirThatKeepsTheUserOutOfTheConfigToo(t *testing.T) {
	for _, flag := range []string{"--yes", "--dry-run"} {
		t.Run(flag, func(t *testing.T) {
			home := sharedHome(t)
			owner, err := fsperm.OwnerName(home)
			if err != nil {
				t.Fatal(err)
			}
			fspermtest.SetAccessList(t, home, "D:P(D;OICI;FR;;;WD)(A;OICI;FA;;;"+fspermtest.UserSID(t)+")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
			t.Cleanup(func() { _ = fsperm.ClearExplicit(home) })
			if _, err := os.ReadFile(filepath.Join(home, "config.json")); !errors.Is(err, fs.ErrPermission) {
				t.Fatalf("reading the config gives %v, want it denied", err)
			}

			got := run(t, "install", "--config-dir", t.TempDir(), flag)

			want := "loadline: " + home + " keeps you out, and Loadline cannot let you back in without widening who else may use it; it belongs to " +
				owner + `: you or an administrator can reset it with icacls "` + home + `" /reset, then run loadline install, ` +
				"then loadline token rotate with the same --config-dir flags as install, since whoever it let in may have read the token\n"
			if got.code != 1 || got.stderr != want || got.stdout != "" {
				t.Errorf("install %s = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", flag, got.code, got.stdout, got.stderr, want)
			}
		})
	}
}

// Windows keeps the config apart from the data directory, and what makes that
// private does nothing for a config the user is kept out of.
func TestInstall_LeavesTheDataDirWithAnUnreadableConfigElsewhere(t *testing.T) {
	for name, flags := range map[string][]string{
		"install":                    {"--yes"},
		"install --port":             {"--yes", "--port", "9123"},
		"install --dry-run":          {"--dry-run"},
		"install --dry-run and port": {"--dry-run", "--port", "9123"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("LOADLINE_HOME", "")
			t.Setenv("LOCALAPPDATA", filepath.Join(root, "local"))
			t.Setenv("APPDATA", filepath.Join(root, "roaming"))
			data := filepath.Join(root, "local", "loadline")
			path := filepath.Join(root, "roaming", "loadline", "config.json")
			writeAll(t, map[string]string{
				path:                         fmt.Sprintf(`{"port":%d}`, porttest.Free(t)),
				filepath.Join(data, "token"): knownToken,
			})
			fspermtest.Permissive(t, data)
			keepFromTheUser(t, path)
			_, denied := os.ReadFile(path)
			others := fspermtest.Others(t, data, fspermtest.Any)

			got := run(t, append([]string{"install", "--config-dir", t.TempDir()}, flags...)...)

			if want := fmt.Sprintf("loadline: read config %s: %v\n", path, denied); got.code != 1 || got.stderr != want {
				t.Errorf("install = %d, stderr:\n%s\nwant 1 and:\n%s", got.code, got.stderr, want)
			}
			if now := fspermtest.Others(t, data, fspermtest.Any); len(others) == 0 || !slices.Equal(now, others) {
				t.Errorf("the data directory admits %q, want it as it was: %q", now, others)
			}
		})
	}
}

// Install puts right what keeps the user out of the config, so the doctor does
// not say that it fails.
func TestDoctor_LeavesAnUnreadableConfigInTheDataDirToInstall(t *testing.T) {
	home := stopHome(t)
	noClaudeOnPath(t)
	path := filepath.Join(home, "config.json")
	writeAll(t, map[string]string{path: fmt.Sprintf(`{"port":%d}`, porttest.Free(t))})
	keepFromTheUser(t, path)
	_, denied := os.ReadFile(path)

	got := run(t, "doctor", "--config-dir", t.TempDir())

	want := fmt.Sprintf("✖ config: read config %s: %v; the checks below use the defaults\n", path, denied)
	if got.code != 1 || !strings.HasPrefix(got.stdout, want) {
		t.Errorf("doctor = %d, stdout:\n%s\nwant 1 and first:\n%s", got.code, got.stdout, want)
	}
	if line := serverLine(t, got.stdout); line != noServerStarts(cli.SealedPlatform.Port) {
		t.Errorf("the doctor's line on the server:\n%s\nwant:\n%s", line, noServerStarts(cli.SealedPlatform.Port))
	}
}

// A config that install has to repair before it can read it may be one it then
// refuses.
func TestInstall_RefusesAConfigItCouldOnlyReadAfterTheRepair(t *testing.T) {
	for name, flags := range map[string][]string{
		"install":        {"--yes"},
		"install --port": {"--yes", "--port", "9123"},
	} {
		t.Run(name, func(t *testing.T) {
			home, dir, old := handOverHome(t)
			holdHistoryUntilGone(t, home, old)
			noStarts(t)
			path := filepath.Join(home, "config.json")
			writeAll(t, map[string]string{path: refusedConfig(old.Port)})
			before := contentsBelow(t, home, dir)
			keepFromTheUser(t, path)

			got := run(t, append([]string{"install", "--config-dir", dir}, flags...)...)

			if want := "loadline: invalid config " + path + ": " + refusedLabel + "\n"; got.code != 1 || got.stderr != want || got.stdout != "" {
				t.Errorf("install = %d, stdout %q, stderr:\n%s\nwant 1, nothing, and:\n%s", got.code, got.stdout, got.stderr, want)
			}
			if after := contentsBelow(t, home, dir); !maps.Equal(after, before) {
				t.Errorf("install changed the files %q to %q", slices.Sorted(maps.Keys(before)), slices.Sorted(maps.Keys(after)))
			}
			if n := old.StopsAsked(); n != 0 || !old.Answers() {
				t.Errorf("the old server was asked to stop %d times and answers: %t; want it left running", n, old.Answers())
			}
		})
	}
}

// The server too puts the data directory right before it reads the token.
func TestServe_RepairsATokenNobodyMayRead(t *testing.T) {
	f := newServeFixture(t)
	f.Token()
	fspermtest.SetAccessList(t, f.Paths.TokenFile, "D:(D;;FR;;;WD)")
	t.Cleanup(func() { _ = fsperm.ClearExplicit(f.Paths.TokenFile) })

	f.Start().Stop(t)

	if list := fspermtest.AccessList(t, f.Paths.TokenFile); list.Denies() {
		t.Errorf("after the server started, %s is still %s", f.Paths.TokenFile, list)
	}
}
