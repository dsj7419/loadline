package datadir_test

import (
	"maps"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dsj7419/loadline/internal/datadir"
	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// put writes content to the file name in home, and returns its path.
func put(t *testing.T, home, name, content string) string {
	t.Helper()
	path := filepath.Join(home, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// contents maps the name of each file at the top of home to what it holds.
func contents(t *testing.T, home string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	held := map[string]string{}
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(home, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		held[entry.Name()] = string(data)
	}
	return held
}

// steps returns what each step that judges the data directory says of home:
// install's first check, the server and install, the creation of the token on
// a hook's path, and doctor.
func steps(t *testing.T, home, top string) map[string]string {
	t.Helper()
	said := map[string]string{}
	for _, step := range []struct {
		name string
		run  func() error
	}{
		{"Verify", func() error { return datadir.Verify(home, top) }},
		{"Secure", func() error { return secured(home, top) }},
		{"Make", func() error { return datadir.Make(home) }},
	} {
		said[step.name] = ""
		if err := step.run(); err != nil {
			said[step.name] = err.Error()
		}
	}
	got, err := datadir.Check(home, top)
	if err != nil {
		t.Errorf("Check: %v", err)
	}
	said["Check"] = got
	return said
}

// On macOS, and under LOADLINE_HOME anywhere, the config file is in the data
// directory. So are the backups that edits of it leave, and for a moment the
// file that the next edit writes first, while a hook or the server looks.
func TestSecure_AcceptsTheConfigFilesBackups(t *testing.T) {
	home, top := newHome(t)
	config := put(t, home, "config.json", "0")
	for _, content := range []string{"1", "2", "3"} {
		held, err := os.ReadFile(config)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fileedit.Apply(t.Context(), config, held, []byte(content), time.Date(2026, 11, 21, 9, 30, 5, 0, time.UTC)); err != nil {
			t.Fatal(err)
		}
	}
	put(t, home, configTemporary, "4")
	before := contents(t, home)
	if _, ok := before["config.json.loadline-20261121-093005-3.bak"]; !ok || len(before) != 6 {
		t.Fatalf("the data directory holds %v; want the token, the config file, three backups and a temporary file", before)
	}

	for step, said := range steps(t, home, top) {
		if said != "" {
			t.Errorf("%s: %s; want the data directory taken", step, said)
		}
	}

	if after := contents(t, home); !maps.Equal(after, before) {
		t.Errorf("the data directory holds %v, want %v as before", after, before)
	}
	for _, stray := range []string{"config.json.bak", "config.json.loadline-mine.bak", ".config.json.loadline-notes.tmp"} {
		path := put(t, home, stray, "x")
		for step, said := range steps(t, home, top) {
			if want := home + " holds " + stray + ", which is not Loadline's"; !strings.HasPrefix(said, want) {
				t.Errorf("%s: %q; want it refused, starting %q", step, said, want)
			}
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// An edit of the config file makes files alone. A folder that has the name of
// one is someone else's, and so is all it holds.
func TestMake_RefusesAFolderNamedLikeABackupOfTheConfigFile(t *testing.T) {
	for _, name := range []string{configBackup, configTemporary} {
		t.Run(name, func(t *testing.T) {
			home, top := newHome(t)
			put(t, home, filepath.Join(name, "notes.txt"), "theirs")

			for step, said := range steps(t, home, top) {
				if want := home + " holds " + name + ", which is not Loadline's"; !strings.HasPrefix(said, want) {
					t.Errorf("%s: %q; want it refused, starting %q", step, said, want)
				}
			}
		})
	}
}

// Nor does an edit make a socket. It is made by its name alone, in the current
// folder, as no system takes a long path for one.
func TestSecure_RefusesASocketNamedLikeABackupOfTheConfigFile(t *testing.T) {
	for _, name := range []string{configBackup, configTemporary} {
		t.Run(name, func(t *testing.T) {
			home, top := newHome(t)
			t.Chdir(home)
			socket, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", name)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = socket.Close() })

			for step, said := range steps(t, home, top) {
				if want := home + " holds " + name + ", which is not Loadline's"; !strings.HasPrefix(said, want) {
					t.Errorf("%s: %q; want it refused, starting %q", step, said, want)
				}
			}
		})
	}
}

// An edit of the config file never gives a file a second name, so one that has
// two is not only what its name says, wherever the other name is. Nothing is
// changed under either, and neither is removed, as the token's own temporary
// name is. The refusal says to remove the name it gives, so that has to be the
// copy's: without config.json the user's port and accounts would be gone.
func TestMake_RefusesAConfigFilesBackupWithAnotherName(t *testing.T) {
	for _, tt := range []struct {
		name string
		// planted is the second name, in the data directory, of the file
		// beside, or of a file elsewhere when beside is "".
		planted, beside string
		// refused is the name the refusal says to remove.
		refused string
	}{
		{name: "a backup, elsewhere", planted: configBackup, refused: configBackup},
		{name: "a temporary file, elsewhere", planted: configTemporary, refused: configTemporary},
		{name: "a backup, for the config file", planted: configBackup, beside: "config.json", refused: configBackup},
		{name: "a backup, for a token being written", planted: configBackup, beside: ".token-1234", refused: configBackup},
		{name: "a backup, for the binary", planted: configBackup, beside: "bin/loadline", refused: configBackup},
		{name: "a temporary file, for the config file", planted: configTemporary, beside: "config.json", refused: configTemporary},
		{name: "a temporary file, for the token", planted: configTemporary, beside: "token", refused: configTemporary},
		{name: "a temporary file, for a token being written", planted: configTemporary, beside: ".token-1234", refused: configTemporary},
		{name: "a temporary file, for another", planted: configTemporary, beside: ".config.json.loadline-5678.tmp", refused: configTemporary},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home, top := newHome(t)
			put(t, home, "config.json", "{}")
			shared, unchanged := sharedFile(t)
			if tt.beside != "" {
				shared = filepath.Join(home, tt.beside)
				if _, err := os.Lstat(shared); err != nil {
					put(t, home, tt.beside, "x")
				}
			}
			if err := os.Link(shared, filepath.Join(home, tt.planted)); err != nil {
				skiptest.OutsideCI(t, "cannot make a hard link here: %v", err)
			}
			before := contents(t, home)

			for step, said := range steps(t, home, top) {
				if want := filepath.Join(home, tt.refused) + " has another name"; !strings.HasPrefix(said, want) {
					t.Errorf("%s: %q; want it refused, starting %q", step, said, want)
				}
			}

			if after := contents(t, home); !maps.Equal(after, before) {
				t.Errorf("the data directory holds %v, want %v as before", after, before)
			}
			unchanged(t)
		})
	}
}
