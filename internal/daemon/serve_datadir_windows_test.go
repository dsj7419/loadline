package daemon_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/daemon"
	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/filetest"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/server/servertest"
)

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

	err := daemon.Serve(ctx, f.Options())

	if err == nil || !strings.Contains(err.Error(), tools+" lets ") {
		t.Errorf("Serve: %v, want %s named as a folder others can move aside", err, tools)
	}
	// Not even the token: whoever moves the folder aside would have it.
	if _, err := os.Lstat(data); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the refused server left %s (%v), want nothing written in a folder it refused", data, err)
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

	err := daemon.Serve(ctx, o)

	if err == nil || !strings.Contains(err.Error(), data+" is a link to "+target) {
		t.Errorf("demo Serve: %v, want %s refused as a link", err, data)
	}
}

// A session that starts beside a running server starts another one, which secures the
// data directory and then gives way.
func TestServe_NotesTheEventsItDroppedFromASpoolOthersCouldWriteTo(t *testing.T) {
	f := newServeFixture(t)
	f.Start()
	if err := fsperm.MkdirAll(f.Paths.SpoolDir); err != nil {
		t.Fatal(err)
	}
	for _, event := range []string{"1-0000000a.json", "2-0000000b.json"} {
		filetest.Write(t, filepath.Join(f.Paths.SpoolDir, event), []byte("{}"))
	}
	fspermtest.Permissive(t, f.Paths.SpoolDir)

	if err := serveOnce(t, f.Options()); !errors.Is(err, daemon.ErrAlreadyServing) {
		t.Fatalf("second Serve: %v, want ErrAlreadyServing", err)
	}

	want := `msg="the spool let other users of the computer write to it, so it was made anew and waiting hook events were dropped" dropped=2`
	if notes := droppedNotes(t, f); len(notes) != 1 || !strings.Contains(notes[0], want) {
		t.Errorf("the log notes %q, want one line with %s", notes, want)
	}
}

// Securing passes over what it can't look into of a spool that was moved aside, which
// the check before a start failure is logged then finds open to others.
func TestServe_NotesTheEventsItDroppedThoughAMovedSpoolIsLeft(t *testing.T) {
	f := newServeFixture(t)
	aside := filepath.Join(f.Paths.DataDir, "spool.remaking-0123456789abcdef")
	bad := filepath.Join(aside, "bad")
	if err := fsperm.MkdirAll(bad); err != nil {
		t.Fatal(err)
	}
	fspermtest.Permissive(t, bad)
	fspermtest.HoldAsRenaming(t, bad)

	f.Start(func(o *daemon.Options) { o.DropWhileSecuring(1, nil) }).Stop(t)

	if problem, err := datadir.Check(f.Paths.DataDir, f.Options().Platform.TrustFrom); err != nil || !strings.HasPrefix(problem, bad) {
		t.Fatalf("Check = %q, %v; want it to find %s open to others, or the test proves nothing", problem, err, bad)
	}
	if notes := droppedNotes(t, f); len(notes) != 1 {
		t.Errorf("the log notes %q, want the dropped event once", notes)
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
