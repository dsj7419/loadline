package fileedit_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	_ "time/tzdata" // New York's time zone, which not every computer has.

	"github.com/dsj7419/loadline/internal/fileedit"
	"github.com/dsj7419/loadline/internal/filetest"
)

func TestIsBackupAndTemporary(t *testing.T) {
	const base = "config.json"
	for kind, names := range map[string][]string{
		"backup": {
			"config.json.loadline-20261121-093005.bak",
			"config.json.loadline-20261121-093005-2.bak",
			"config.json.loadline-20261121-093005-10.bak",
			"config.json.loadline-20261121-093005-100.bak",
			"config.json.loadline-20280229-235959.bak",
		},
		"temporary": {
			".config.json.loadline-0.tmp",
			".config.json.loadline-7.tmp",
			".config.json.loadline-4294967295.tmp",
		},
		"neither": {
			"config.json", "config.json.bak", "config.json.tmp", ".config.json.tmp", "config.json.old",

			// No time, half of one, or one that no clock shows.
			"config.json.loadline.bak", "config.json.loadline-.bak", "config.json.loadline-mine.bak",
			"config.json.loadline-2026.bak", "config.json.loadline-20261121.bak", "config.json.loadline-20261121-0930.bak",
			"config.json.loadline-20261399-250000.bak", "config.json.loadline-20270229-120000.bak",
			"config.json.loadline-20261121-240000.bak", "config.json.loadline-20261121-236000.bak",
			"config.json.loadline-20261121-235960.bak", "config.json.loadline-00000000-000000.bak",
			"config.json.loadline-20261121_093005.bak", "config.json.loadline-2026-11-21-09.bak",

			// Apply counts the backups of one second from 2 to 100, without a
			// leading zero.
			"config.json.loadline-20261121-093005-.bak", "config.json.loadline-20261121-0930052.bak",
			"config.json.loadline-20261121-093005-0.bak", "config.json.loadline-20261121-093005-1.bak",
			"config.json.loadline-20261121-093005-01.bak", "config.json.loadline-20261121-093005-02.bak",
			"config.json.loadline-20261121-093005--2.bak", "config.json.loadline-20261121-093005-+2.bak",
			"config.json.loadline-20261121-093005-2-2.bak", "config.json.loadline-20261121-093005-٢.bak",
			"config.json.loadline-20261121-093005-101.bak",
			"config.json.loadline-20261121-093005-18446744073709551618.bak",
			"config.json.loadline-20261121-093005-" + strings.Repeat("9", 180) + ".bak",

			// Another ending, a stream of the file on Windows, or more around
			// the name.
			"config.json.loadline-20261121-093005", "config.json.loadline-20261121-093005.tmp",
			"config.json.loadline-20261121-093005.bak.old", "config.json.loadline-20261121-093005.bak ",
			"config.json.loadline-20261121-093005.bak:notes", "config.json.loadline-20261121-093005:2.bak",
			" config.json.loadline-20261121-093005.bak", ".config.json.loadline-20261121-093005.bak",
			"copy of config.json.loadline-20261121-093005.bak", "bin/config.json.loadline-20261121-093005.bak",

			// Apply writes these letters and no others, also where the file
			// system would take one case for the other.
			"Config.json.loadline-20261121-093005.bak", "config.json.Loadline-20261121-093005.bak",
			"config.json.loadline-20261121-093005.BAK", ".config.json.loadline-7.TMP",

			// Another file's.
			"settings.json.loadline-20261121-093005.bak", ".settings.json.loadline-7.tmp",
			"loadline-20261121-093005.bak", ".loadline-7.tmp",

			// The number alone, without what stands before or after it.
			"7.tmp", ".config.json.loadline-7",

			// Between the dash and the ending stands a number of 32 bits.
			".config.json.loadline-.tmp", ".config.json.loadline.tmp", ".config.json.loadline-notes.tmp",
			".config.json.loadline-07.tmp", ".config.json.loadline-+7.tmp", ".config.json.loadline--7.tmp",
			".config.json.loadline-7 .tmp", ".config.json.loadline-0x7.tmp", ".config.json.loadline-1_0.tmp",
			".config.json.loadline-٧.tmp", ".config.json.loadline-7:notes.tmp", ".config.json.loadline-7.tmp:notes",
			".config.json.loadline-4294967296.tmp", ".config.json.loadline-20261121093005.tmp",
			".config.json.loadline-18446744073709551615.tmp", ".config.json.loadline-" + strings.Repeat("9", 180) + ".tmp",
			".config.json.loadline-7.tmp.tmp", ".config.json.loadline-7.bak", "config.json.loadline-7.tmp",
			"..config.json.loadline-7.tmp", "bin/.config.json.loadline-7.tmp",
		},
	} {
		for _, name := range names {
			if got, want := fileedit.IsBackup(base, name), kind == "backup"; got != want {
				t.Errorf("IsBackup(%q, %q) = %t, want %t", base, name, got, want)
			}
			if got, want := fileedit.IsTemporary(base, name), kind == "temporary"; got != want {
				t.Errorf("IsTemporary(%q, %q) = %t, want %t", base, name, got, want)
			}
		}
	}
}

// A backup is stamped in the zone of the time Apply is given, the user's own.
// Its name is read alike wherever the computer is: this one shows an hour that
// New York's clocks skipped, as a backup made elsewhere can.
func TestIsBackup_ReadsAStampInAnyTimeZone(t *testing.T) {
	newYork, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	previous := time.Local
	time.Local = newYork
	t.Cleanup(func() { time.Local = previous })
	path := filepath.Join(t.TempDir(), "config.json")
	filetest.Write(t, path, []byte("0"))

	backup, err := fileedit.Apply(t.Context(), path, []byte("0"), []byte("1"), time.Date(2026, 11, 21, 4, 30, 5, 0, newYork))

	if want := path + ".loadline-20261121-043005.bak"; err != nil || backup != want {
		t.Errorf("Apply = %q, %v; want the backup %q", backup, err, want)
	}
	if skipped := "config.json.loadline-20260308-023000.bak"; !fileedit.IsBackup("config.json", skipped) {
		t.Errorf("IsBackup(%q) = false in New York, want true", skipped)
	}
}

// Whoever judges a folder that Apply writes in goes by the names, so each
// file it makes there has to have one.
func TestApply_NamesItsFilesAsTheParserReadsThem(t *testing.T) {
	for _, base := range []string{"config.json", "settings.json", "a-2.bak"} {
		t.Run(base, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, base)
			filetest.Write(t, path, []byte("0"))
			var while []string
			fileedit.SetBeforeRecheck(t, func() { while = filetest.Names(t, dir) })

			for i, content := range []string{"1", "2", "3"} {
				backup, err := fileedit.Apply(t.Context(), path, filetest.Read(t, path), []byte(content), applyTime)
				if err != nil {
					t.Fatal(err)
				}

				if name := filepath.Base(backup); !fileedit.IsBackup(base, name) {
					t.Errorf("IsBackup(%q, %q) = false for the backup Apply made", base, name)
				}
				temporary, backups := 0, 0
				for _, name := range while {
					switch {
					case fileedit.IsTemporary(base, name):
						temporary++
					case fileedit.IsBackup(base, name):
						backups++
					case name != base:
						t.Errorf("while Apply wrote, the folder held %q, which neither IsBackup nor IsTemporary takes", name)
					}
				}
				if temporary != 1 || backups != i+1 {
					t.Errorf("while Apply wrote, %q held %d temporary files and %d backups, want 1 and %d", while, temporary, backups, i+1)
				}
				if left := filetest.Names(t, dir); slices.ContainsFunc(left, func(name string) bool { return fileedit.IsTemporary(base, name) }) {
					t.Errorf("Apply left a temporary file: %q", left)
				}
			}
		})
	}
}

// A file someone else named much like a temporary one, however old, is not
// Apply's to remove, nor is a folder with just such a name, even an empty one.
func TestApply_KeepsAFileNamedMuchLikeALeftover(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	filetest.Write(t, path, []byte("{}"))
	const folder = ".settings.json.loadline-7.tmp"
	theirs := []string{
		".settings.json.loadline-07.tmp", ".settings.json.loadline-7 copy.tmp", ".settings.json.loadline-notes.tmp", folder,
	}
	for _, name := range theirs {
		theirPath := filepath.Join(dir, name)
		if name == folder {
			if err := os.Mkdir(theirPath, 0o700); err != nil {
				t.Fatal(err)
			}
		} else {
			filetest.Write(t, theirPath, []byte("theirs"))
		}
		if err := os.Chtimes(theirPath, applyTime.AddDate(-1, 0, 0), applyTime.AddDate(-1, 0, 0)); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := fileedit.Apply(t.Context(), path, []byte("{}"), []byte(`{"model":"sonnet"}`), applyTime); err != nil {
		t.Fatal(err)
	}

	left := filetest.Names(t, dir)
	for _, name := range theirs {
		if !slices.Contains(left, name) {
			t.Errorf("Apply removed %q, which it did not write", name)
		}
	}
}
