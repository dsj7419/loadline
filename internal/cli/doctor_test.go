package cli_test

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/cli"
	"github.com/dsj7419/loadline/internal/clocktest"
	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/daemon/daemontest"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/server/servertest"
	"github.com/dsj7419/loadline/internal/serverlock"
	"github.com/dsj7419/loadline/internal/wire"
)

// writeClaude writes a stand-in for claude that prints output, whatever its
// arguments, and returns its path.
func writeClaude(t *testing.T, output string) string {
	t.Helper()

	path, script := filepath.Join(t.TempDir(), "claude"), "#!/bin/sh\necho '"+output+"'\n"
	if runtime.GOOS == "windows" {
		path, script = path+".cmd", "@echo off\r\necho "+output+"\r\n"
	}
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDoctor_PassesEveryCheckOnceInstalled(t *testing.T) {
	t.Setenv("LOADLINE_HOME", t.TempDir())
	f := daemontest.New(t, cli.SealedPlatform, cli.Version)
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatalf("DefaultPaths: %v", err)
	}
	f.Paths = paths
	f.WriteConfig(fmt.Sprintf(`{"port":%d,"claudePath":%q}`, f.Port, writeClaude(t, "2.1.330 (Claude Code)")))
	// Behind by an hour, the server's clock makes what it hears as it starts
	// too old to count, so that no feed's age depends on the real time.
	f.Clock = clocktest.New(time.Now().Add(-time.Hour))
	dir := t.TempDir()
	// Installed before the server starts: install hands a server it finds
	// over to the binary it puts in place.
	if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
		t.Fatalf("install = %d, stderr %q", got.code, got.stderr)
	}
	f.Start()

	got := run(t, "doctor", "--config-dir", dir)

	want := "" +
		"✔ claude: 2.1.330\n" +
		"✔ data directory: " + paths.DataDir + "\n" +
		"✔ token: " + paths.TokenFile + "\n" +
		"✔ settings " + filepath.Join(dir, "settings.json") + ": wired\n" +
		"✔ binary: " + filepath.FromSlash(selfinstall.Path(paths.DataDir)) + "\n" +
		"✔ server: running at " + wire.BaseURL(f.Port) + "\n" +
		"✔ hook feed: no active sessions\n" +
		"✔ status line feed: no active sessions\n" +
		"✔ OpenTelemetry feed: no active sessions\n" +
		"✔ poll feed: no active sessions\n"
	if got.code != 0 || got.stdout != want || got.stderr != "" {
		t.Errorf("doctor = %d, stderr %q, stdout:\n%s\nwant 0 and:\n%s", got.code, got.stderr, got.stdout, want)
	}
}

func TestDoctor_FailsBeforeInstallAndChangesNothing(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	port := porttest.Free(t)
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q}`, port, filepath.Join(home, "no-claude"))
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	// Whatever the temporary folder passes down on this machine, home admits
	// only the user, as a data directory Loadline made does.
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}
	missing, unwired := t.TempDir(), t.TempDir()
	writeSettings(t, unwired, `{"model": "opus"}`)

	got := run(t, "doctor", "--config-dir", missing, "--config-dir", unwired)

	want := "" +
		"✖ claude: not found; install Claude Code, or set claudePath in the Loadline config\n" +
		"✔ data directory: " + home + "\n" +
		"✖ token: " + filepath.Join(home, "token") + " does not exist; run loadline install\n" +
		"✖ settings " + filepath.Join(missing, "settings.json") + ": not wired: the file does not exist; run loadline install\n" +
		"✖ settings " + filepath.Join(unwired, "settings.json") + ": not wired: install would change " +
		"hooks.SessionStart, hooks.SessionEnd, hooks.UserPromptSubmit and 18 more; run loadline install\n" +
		"✖ binary: " + filepath.FromSlash(selfinstall.Path(home)) + " does not exist; run loadline install\n" +
		"✖ server: no Loadline server answers at " + wire.BaseURL(port) +
		"; the next Claude Code session starts it, or run loadline serve\n" +
		"✖ feeds: cannot be checked while the server is down\n"
	if got.code != 1 || got.stdout != want || got.stderr != "" {
		t.Errorf("doctor = %d, stderr %q, stdout:\n%s\nwant 1 and:\n%s", got.code, got.stderr, got.stdout, want)
	}
	if names := filetest.Names(t, home); !slices.Equal(names, []string{"config.json"}) {
		t.Errorf("Loadline's home holds %q after doctor, want only config.json", names)
	}
	if names := filetest.Names(t, missing); len(names) != 0 {
		t.Errorf("doctor created %q in a config dir", names)
	}
	if settings := readSettings(t, unwired); settings != `{"model": "opus"}` {
		t.Errorf("doctor changed the settings to %q", settings)
	}
}

// silentHome is a private Loadline home whose config names a port nothing
// listens on, and the port it names.
func silentHome(t *testing.T) (home string, port int) {
	t.Helper()
	home, port = stopHome(t), porttest.Free(t)
	writeConfigPort(t, home, port)
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}
	return home, port
}

// serverLine returns the doctor's line on the server, without its mark.
func serverLine(t *testing.T, stdout string) string {
	t.Helper()
	for line := range strings.Lines(stdout) {
		for _, mark := range []string{"✖", "!"} {
			if detail, ok := strings.CutPrefix(line, mark+" server: "); ok {
				return strings.TrimSuffix(detail, "\n")
			}
		}
	}
	t.Fatalf("no server check that failed or warned in:\n%s", stdout)
	return ""
}

// noServerStarts is the doctor's line for a silent port while the config does
// not load.
func noServerStarts(port int) string {
	return "no Loadline server answers at " + wire.BaseURL(port) + "; no server starts until the config is put right"
}

// noServer is the doctor's line for a silent port that no other server
// accounts for.
func noServer(port int) string {
	return "no Loadline server answers at " + wire.BaseURL(port) + "; the next Claude Code session starts it, or run loadline serve"
}

// assertDoctorNamesHolder runs the doctor while nothing listens on the
// configured port and the lock's file records a server on another, given
// its port or not. While that server's process runs, the doctor's line on
// the server is the one want makes of the two ports. Once it has exited,
// leaving its record behind, the doctor names no server.
func assertDoctorNamesHolder(t *testing.T, given bool, want func(port, elsewhere int) string) {
	t.Helper()

	t.Run("while it runs", func(t *testing.T) {
		home, port := silentHome(t)
		elsewhere := porttest.Free(t)
		record := leaveRecord(t, filepath.Join(home, "server.lock"), serverlock.Holder{Port: elsewhere, PID: os.Getpid(), PortGiven: given})

		got := run(t, "doctor", "--config-dir", t.TempDir())

		if line, want := serverLine(t, got.stdout), want(port, elsewhere); got.code != 1 || line != want {
			t.Errorf("doctor = %d, its line on the server:\n%s\nwant 1 and:\n%s", got.code, line, want)
		}
		assertHomeHolds(t, home, record)
	})

	t.Run("once its process has exited", func(t *testing.T) {
		home, port := silentHome(t)
		record := leaveRecord(t, filepath.Join(home, "server.lock"),
			serverlock.Holder{Port: porttest.Free(t), PID: goneProcess(t), PortGiven: given})

		got := run(t, "doctor", "--config-dir", t.TempDir())

		if line := serverLine(t, got.stdout); got.code != 1 || line != noServer(port) {
			t.Errorf("doctor = %d, its line on the server:\n%s\nwant 1 and:\n%s", got.code, line, noServer(port))
		}
		assertHomeHolds(t, home, record)
	})
}

// Install leaves a server started with serve --port where it is, so the
// doctor says what stops it.
func TestDoctor_NamesAServePortServerThatHoldsTheDataDirectory(t *testing.T) {
	assertDoctorNamesHolder(t, true, func(port, elsewhere int) string {
		return fmt.Sprintf("no Loadline server answers at %s; the server on port %d, started with serve --port, holds the data directory, "+
			"so none starts on port %d while it runs: run loadline stop --port %d", wire.BaseURL(port), elsewhere, port, elsewhere)
	})
}

// Install moves a server that a port change in the config left on the old
// port.
func TestDoctor_NamesTheOldPortsServerAfterAPortChange(t *testing.T) {
	assertDoctorNamesHolder(t, false, func(port, elsewhere int) string {
		return fmt.Sprintf("no Loadline server answers at %s; the server on port %d, from before the port changed, holds the data directory: "+
			"run loadline install, which moves it to port %d or says what to do instead", wire.BaseURL(port), elsewhere, port)
	})
}

// Anyone a data directory lets in can write a record that names a port of
// theirs, and loadline stop --port would send the token there. The doctor
// takes no server's name from one, and leaves the file as it is.
func TestDoctor_ReadsNoLockInADataDirectoryThatAdmitsOthers(t *testing.T) {
	home := sharedHome(t)
	cfg, err := config.Load(filepath.Join(home, "config.json"), home)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "server.lock")
	record := leaveRecord(t, path, serverlock.Holder{Port: porttest.Free(t), PID: os.Getpid(), PortGiven: true})
	// Long past, so that any write shows.
	if err := os.Chtimes(path, t0, t0); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", t.TempDir())

	if want := "✖ data directory: " + home + " is not private"; got.code != 1 || !strings.Contains(got.stdout, want) {
		t.Fatalf("doctor = %d, stdout:\n%s\nwant 1 and %q", got.code, got.stdout, want)
	}
	if line := serverLine(t, got.stdout); line != noServer(cfg.Port) {
		t.Errorf("the doctor's line on the server:\n%s\nwant:\n%s", line, noServer(cfg.Port))
	}
	assertHomeHolds(t, home, record)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(t0) {
		t.Errorf("the lock's file was written at %v, want it left as it was at %v", info.ModTime(), t0)
	}
}

// With a config that does not load and names no port, the doctor checks the
// default port, which need not be the one the running server took from the
// config before it broke. No port changed then, and install, which refuses that
// config, moves nothing.
func TestDoctor_NamesNoServerOnAnotherPortWithoutTheConfigsOwn(t *testing.T) {
	home := stopHome(t)
	noClaudeOnPath(t)
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"theme": "dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}
	leaveRecord(t, filepath.Join(home, "server.lock"), serverlock.Holder{Port: porttest.Free(t), PID: os.Getpid()})

	got := run(t, "doctor", "--config-dir", t.TempDir())

	fallbackPort := cli.SealedPlatform.Port
	if line := serverLine(t, got.stdout); got.code != 1 || line != noServerStarts(fallbackPort) {
		t.Errorf("doctor = %d, its line on the server:\n%s\nwant 1 and:\n%s", got.code, line, noServerStarts(fallbackPort))
	}
}

// A fault elsewhere in the config hides neither its port nor the server that
// keeps another from starting there.
func TestDoctor_NamesTheServerInTheWayBesideAFaultInTheConfig(t *testing.T) {
	home := stopHome(t)
	noClaudeOnPath(t)
	port, elsewhere := porttest.Free(t), porttest.Free(t)
	if err := os.WriteFile(filepath.Join(home, "config.json"), fmt.Appendf(nil, `{"port":%d,"theme":"dark"}`, port), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}
	leaveRecord(t, filepath.Join(home, "server.lock"), serverlock.Holder{Port: elsewhere, PID: os.Getpid(), PortGiven: true})

	got := run(t, "doctor", "--config-dir", t.TempDir())

	want := fmt.Sprintf("no Loadline server answers at %s; no server starts until the config is put right; "+
		"the server on port %d, started with serve --port, holds the data directory, so none starts on port %d while it runs: run loadline stop --port %d", wire.BaseURL(port), elsewhere, port, elsewhere)
	if line := serverLine(t, got.stdout); got.code != 1 || line != want {
		t.Errorf("doctor = %d, its line on the server:\n%s\nwant 1 and:\n%s", got.code, line, want)
	}
}

// A project that names no account is a line of its own, which says what the
// labels are and how the main account gets one, and the other checks still
// run, on the port the config names.
func TestDoctor_ReportsAProjectNamingNoAccount(t *testing.T) {
	home := stopHome(t)
	noClaudeOnPath(t)
	port := porttest.Free(t)
	contents := fmt.Sprintf(`{"port":%d,"accounts":[{"configDir":%q,"label":"Main"}],"projects":[{"path":%q,"account":"Nope"}]}`,
		port, filepath.Join(home, ".claude"), filepath.Join(home, "work"))
	path := filepath.Join(home, "config.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", t.TempDir())

	line, others, _ := strings.Cut(got.stdout, "\n")
	want := "✖ config: invalid config " + path + `: projects[0].account "Nope" names no account; ` +
		`the accounts with labels are "Main"; to name the main account, add {"configDir": "~/.claude", "label": "Main 2"} to accounts` + cli.UntilPutRight +
		fmt.Sprintf("the checks below use its port, %d, and the defaults for the rest", port)
	if got.code != 1 || line != want {
		t.Errorf("doctor = %d, its first line:\n%s\nwant 1 and:\n%s", got.code, line, want)
	}
	for _, check := range []string{"✖ claude: not found", "✔ data directory: " + home, "✖ server: " + noServerStarts(port)} {
		if !strings.Contains(others, check) {
			t.Errorf("doctor printed:\n%s\nwant a line with %q", others, check)
		}
	}
}

// Such a config loads, so a server starts all the same.
func TestDoctor_WarnsOfTwoAccountsForOneFolder(t *testing.T) {
	home, port := silentHome(t)
	top := t.TempDir()
	folder, link := filepath.Join(top, "work"), filepath.Join(top, "link")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.LinkFolder(t, link, folder)
	contents := fmt.Sprintf(`{"port":%d,"claudePath":%q,"accounts":[{"configDir":%q,"label":"Work"},{"configDir":%q,"label":"Link"}]}`,
		port, filepath.Join(home, "no-claude"), folder, link)
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", t.TempDir())

	want := "✖ claude: not found"
	if runtime.GOOS != "darwin" {
		want = fmt.Sprintf("! config: several accounts lead to the folder %q: accounts[0] %q, accounts[1] %q; "+
			"only one entry in accounts can stand for a folder, so take out the others\n", config.ResolveConfigDir(folder, ""), folder, link) + want
	}
	if !strings.HasPrefix(got.stdout, want) {
		t.Errorf("doctor printed:\n%s\nwant first:\n%s", got.stdout, want)
	}
	if line := serverLine(t, got.stdout); line != noServer(port) {
		t.Errorf("the line on the server is\n%s\nwant\n%s", line, noServer(port))
	}
}

// A label with a joined emoji, or with a word that is spelled with a
// zero-width non-joiner, is printed as it stands in the config.
func TestDoctor_PrintsALabelWithJoinersAsItIs(t *testing.T) {
	home := stopHome(t)
	noClaudeOnPath(t)
	labels := []string{"\U0001f468\u200d\U0001f469\u200d\U0001f467", "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645"}
	contents := fmt.Sprintf(`{"accounts":[{"configDir":"~/.claude","label":"%s"},{"configDir":"~/.claude-b","label":"%s"}],`+
		`"projects":[{"path":"~/work","account":"Nope"}]}`, labels[0], labels[1])
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", t.TempDir())

	if want := `the accounts with labels are "` + labels[0] + `", "` + labels[1] + `";`; !strings.Contains(got.stdout, want) {
		t.Errorf("doctor printed:\n%+q\nwant a line with\n%+q", got.stdout, want)
	}
}

// A folder's name can hold a line or a paragraph separator, at which some
// terminals break the line, so each becomes a space, in the name of a check
// as in what it found.
func TestDoctor_PrintsLineSeparatorsInAFolderAsSpaces(t *testing.T) {
	parent := t.TempDir()
	home, configDir := filepath.Join(parent, "load\u2028line\u2029home"), filepath.Join(parent, "con\u2028fig\u2029dir")
	for _, dir := range []string{home, configDir} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("LOADLINE_HOME", home)
	writeConfigPort(t, home, porttest.Free(t))
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", configDir)

	for _, want := range []string{
		"✔ data directory: " + filepath.Join(parent, "load line home") + "\n",
		"✖ settings " + filepath.Join(parent, "con fig dir", "settings.json") + ": not wired",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("doctor printed:\n%+q\nwant a line with\n%+q", got.stdout, want)
		}
	}
}

// A label that 0.1.1 took and this version refuses is named with the
// character in it, which the user cannot see.
func TestDoctor_NamesTheInvisibleCharacterInALabel(t *testing.T) {
	home := stopHome(t)
	noClaudeOnPath(t)
	path := filepath.Join(home, "config.json")
	port := porttest.Free(t)
	if err := os.WriteFile(path, []byte(refusedConfig(port)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}

	got := run(t, "doctor", "--config-dir", t.TempDir())

	want := "✖ config: invalid config " + path + ": " + refusedLabel + cli.UntilPutRight +
		fmt.Sprintf("the checks below use its port, %d, and the defaults for the rest\n", port)
	if got.code != 1 || !strings.HasPrefix(got.stdout, want) {
		t.Errorf("doctor = %d, stdout:\n%s\nwant 1 and first:\n%s", got.code, got.stdout, want)
	}
}

// What the doctor says install will do with a server of another version is
// what install then does.
func TestDoctor_SaysWhatInstallDoesWithAServerOfAnotherVersion(t *testing.T) {
	const handsOver = "run loadline install to hand the server over"
	const handsOverOrSays = "run loadline install, which hands the server over or says what to do instead"
	const leaves = "loadline install leaves it running, as it may be a demo, or belong to another installation; " +
		"to replace it, run loadline stop, which stops it or says how to end it, and a running session starts the new one; " +
		"if stop says that it belongs to another installation, set another port in the config, then run loadline install again"
	const refuses = "loadline install and loadline stop leave it running, as it holds a different token than this installation's: " +
		"end its process if it is yours, "
	another := servertest.Ours(servertest.Token(2))
	for _, tc := range []struct {
		name string
		edit []func(*servertest.Server)
		// recorded says the server holds the history, recorded on its port.
		recorded bool
		// newBinary says the installed binary is not the one that runs.
		newBinary   bool
		shown, says string
		// asked is how often install asks the server to stop.
		asked       int
		installSays string
	}{
		{
			name: "a server that holds the history", edit: []func(*servertest.Server){named("0.0.1")}, recorded: true,
			shown: "0.0.1", says: handsOver, asked: 1, installSays: "in place of 0.0.1 from an earlier install",
		},
		{
			name: "a demo of an earlier version", edit: []func(*servertest.Server){named("0.1.1")},
			shown: "0.1.1", says: leaves, installSays: "and was left running",
		},
		{
			name: "a version Loadline could not have", edit: []func(*servertest.Server){named("0.1.1\x1b[2K")}, recorded: true,
			shown: "another version", says: leaves, installSays: "and was left running",
		},
		{
			name: "a demo of an earlier version, with a new binary", edit: []func(*servertest.Server){named("0.1.1")}, newBinary: true,
			shown: "0.1.1", says: handsOverOrSays, asked: 1, installSays: "Restarted the Loadline server on 0.2.0-test",
		},
		{
			name: "0.1.0's server, with a new binary", edit: []func(*servertest.Server){servertest.Earlier(http.StatusMethodNotAllowed)}, newBinary: true,
			shown: "0.1.0", says: handsOverOrSays, asked: 1, installSays: "which cannot be asked to stop",
		},
		{
			name: "another installation's server, with a new binary", edit: []func(*servertest.Server){named("0.1.1"), another}, newBinary: true,
			shown: "0.1.1", says: refuses + "or set another port in the config, then run loadline install again", asked: 1, installSays: "did not take this installation's token",
		},
		{
			name: "a server that holds the history and another token", edit: []func(*servertest.Server){named("0.1.1"), another}, recorded: true,
			shown: "0.1.1", says: refuses + "then run loadline install again", asked: 1, installSays: "did not take this installation's token",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, dir, fake := installedHome(t, tc.edit...)
			if tc.recorded {
				holdHistoryUntilGone(t, home, fake)
			}
			if tc.newBinary {
				if err := os.WriteFile(filepath.FromSlash(selfinstall.Path(home)), []byte("an earlier loadline"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cli.SetServerSpawn(t, func(string, ...string) error {
				fakeAt(t, fake.Port, named("0.2.0-test"))
				return nil
			})

			checked := run(t, "doctor", "--config-dir", dir)
			installed := run(t, "install", "--config-dir", dir, "--yes")

			want := fmt.Sprintf("! server: running at %s, on %s, not this loadline's 0.2.0-test: %s\n", wire.BaseURL(fake.Port), tc.shown, tc.says)
			if !strings.Contains(checked.stdout, want) {
				t.Errorf("doctor's stdout lacks %q:\n%s", want, checked.stdout)
			}
			if installed.code != 0 || !strings.Contains(installed.stdout, tc.installSays) || fake.StopsAsked() != tc.asked {
				t.Errorf("install = %d, asked the server to stop %d times, stdout:\n%s\nwant 0, %d and %q",
					installed.code, fake.StopsAsked(), installed.stdout, tc.asked, tc.installSays)
			}
		})
	}
}

// After a change of port, install moves no server to a port where another
// program answers. The doctor names that program too, as install does,
// instead of sending the user to an install that only then says so.
func TestDoctor_NamesAnotherProgramOnTheNewPortAsInstallDoes(t *testing.T) {
	_, dir, old, port := portChangeHome(t, ownerSettings)
	servertest.ServeOn(t, port, http.NotFound)
	noStarts(t)

	checked := run(t, "doctor", "--config-dir", dir)
	installed := run(t, "install", "--config-dir", dir, "--yes")

	taken := fmt.Sprintf("another program has the configured port %d, so no server can start there, and the ", port)
	const makeWay = "stop that program or set another port in the config, then run loadline install again\n"
	want := fmt.Sprintf("✖ server: no Loadline server answers at %s; %sserver on port %d, from before the port changed, holds the data directory: %s",
		wire.BaseURL(port), taken, old.Port, makeWay)
	if checked.code != 1 || !strings.Contains(checked.stdout, want) {
		t.Errorf("doctor = %d, stdout lacks %q:\n%s", checked.code, want, checked.stdout)
	}
	if installed.code != 1 || !strings.Contains(installed.stderr, taken) || !strings.HasSuffix(installed.stderr, makeWay) {
		t.Errorf("install = %d, stderr %q; want 1 and the same words", installed.code, installed.stderr)
	}
}

// A server started with serve --port holds the history, so another port in the
// config is not enough when something else has the configured one. The doctor
// says what ends that server too, and whoever follows it is done.
func TestDoctor_SaysWhatEndsAServePortServerWhileThePortIsTaken(t *testing.T) {
	for name, take := range map[string]func(t *testing.T, port int){
		"by another program": func(t *testing.T, port int) {
			t.Helper()
			servertest.ServeOn(t, port, http.NotFound)
		},
		"by another installation's server": func(t *testing.T, port int) {
			t.Helper()
			fakeAt(t, port, named("0.1.1"), servertest.Ours(servertest.Token(2)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			setVersion(t, "0.2.0-test")
			cli.SetElevated(t, false)
			home, dir := sandbox(t, ownerSettings)
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 {
				t.Fatalf("the first install: %s", got.stderr)
			}
			chosen := servertest.Start(t, servertest.Ours(installToken(t, home)), named("0.2.0-test"))
			holdHistoryGivenPort(t, home, chosen)
			port := porttest.Free(t)
			writeConfigPort(t, home, port)
			take(t, port)
			noStarts(t)

			line := serverLine(t, run(t, "doctor", "--config-dir", dir).stdout)

			for _, want := range []string{
				"set another port in the config, then run loadline install again; ",
				fmt.Sprintf("the server on port %d, started with serve --port, holds the data directory, so none starts on port %d while it runs: run loadline stop --port %d",
					chosen.Port, port, chosen.Port),
			} {
				if !strings.Contains(line, want) {
					t.Errorf("the doctor's line on the server:\n%s\nlacks %q", line, want)
				}
			}
			writeConfigPort(t, home, porttest.Free(t))
			if got := run(t, "stop", "--port", strconv.Itoa(chosen.Port)); got.code != 0 {
				t.Errorf("stop = %d, stderr %q", got.code, got.stderr)
			}
			if got := run(t, "install", "--config-dir", dir, "--yes"); got.code != 0 || got.stderr != "" || strings.Contains(got.stdout, "Note:") {
				t.Errorf("install = %d, stderr %q, stdout:\n%s\nwant 0 and nothing left in the way", got.code, got.stderr, got.stdout)
			}
		})
	}
}

// When no port can be read from the config, the doctor checks the default one.
// That is not the configured one: the config may name another.
func TestDoctor_CallsAPortItGuessedTheDefault(t *testing.T) {
	home, dir := sandbox(t, ownerSettings)
	noClaudeOnPath(t)
	port := porttest.Free(t)
	platform := cli.SealedPlatform
	platform.Port = port
	servertest.ServeOn(t, port, http.NotFound)
	if err := os.WriteFile(filepath.Join(home, "config.json"), []byte(`{"port": 4242,}`), 0o600); err != nil {
		t.Fatal(err)
	}

	got := runWith(t.Context(), platform, "doctor", "--config-dir", dir)

	want := fmt.Sprintf("no Loadline server answers at %s; another program has the default port %d, and the config, which cannot be read, may name another: "+
		"fix the config first, then run loadline doctor again", wire.BaseURL(port), port)
	if line := serverLine(t, got.stdout); got.code != 1 || line != want {
		t.Errorf("doctor = %d, its line on the server:\n%s\nwant 1 and:\n%s", got.code, line, want)
	}
}

func TestDoctor_RejectsArguments(t *testing.T) {
	tests := []struct {
		args   []string
		stderr string
	}{
		{args: []string{"doctor", "extra"}, stderr: `loadline doctor: unexpected argument "extra"`},
		{args: []string{"doctor", "--yes"}, stderr: "flag provided but not defined: --yes"},
	}
	for _, tt := range tests {
		got := run(t, tt.args...)

		if got.code != 2 || got.stdout != "" || !strings.Contains(got.stderr, tt.stderr) {
			t.Errorf("%q = %d, stdout %q, stderr %q; want 2 and %q", tt.args, got.code, got.stdout, got.stderr, tt.stderr)
		}
	}
}

func TestRun_HelpListsDoctor(t *testing.T) {
	if got := run(t, "help"); !strings.Contains(got.stdout, "\n  doctor ") {
		t.Errorf("usage lacks doctor:\n%s", got.stdout)
	}
}

func TestDoctor_NamesAnInstalledProgramThatIsAnother(t *testing.T) {
	for name, tt := range map[string]struct {
		installed func(t *testing.T, paths config.Paths)
		line      func(program string, err error) string
	}{
		"this version": {daemontest.InstallThis, func(program string, _ error) string { return "✔ binary: " + program }},
		"another version": {daemontest.InstallAnother, func(program string, _ error) string {
			return "! binary: " + program + " is another version than this loadline; loadline install replaces it with this one, " + cli.Version
		}},
		"a program that cannot be read": {daemontest.InstallUnreadable, func(_ string, err error) string {
			return fmt.Sprintf("! binary: cannot be compared with this loadline: %v", err)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			serveHome(t, porttest.Free(t))
			paths, err := config.DefaultPaths()
			if err != nil {
				t.Fatal(err)
			}
			tt.installed(t, paths)
			_, err = selfinstall.AnotherInstalled(paths.DataDir)

			got := run(t, "doctor", "--config-dir", t.TempDir())

			want := tt.line(filepath.FromSlash(selfinstall.Path(paths.DataDir)), err)
			if !strings.Contains(got.stdout, "\n"+want+"\n") {
				t.Errorf("doctor's stdout lacks %q:\n%s", want, got.stdout)
			}
		})
	}
}
