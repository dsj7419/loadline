// Package filetest reads, writes, lists and names files for a test, and fails
// the test where it cannot.
package filetest

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"
)

// Read returns what the file at path holds.
func Read(tb testing.TB, path string) []byte {
	tb.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // G304: a file the test names
	if err != nil {
		tb.Fatalf("read %s: %v", path, err)
	}
	return data
}

// Fixture returns what the file called name holds in the testdata folder of
// the package under test.
func Fixture(tb testing.TB, name string) []byte {
	tb.Helper()
	return Read(tb, filepath.Join("testdata", name))
}

// Write makes path a file that holds data, in place of what it held.
func Write(tb testing.TB, path string, data []byte) {
	tb.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		tb.Fatalf("write %s: %v", path, err)
	}
}

// Remove takes away path, a file, a link or an empty folder.
func Remove(tb testing.TB, path string) {
	tb.Helper()
	if err := os.Remove(path); err != nil {
		tb.Fatal(err)
	}
}

// Names lists the names in dir, sorted.
func Names(tb testing.TB, dir string) []string {
	tb.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		tb.Fatalf("read dir %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Tree describes everything in top, no link followed: what each path is, and
// what a file holds or where a link leads. It names a path from top, with
// forward slashes, and top itself ".".
func Tree(tb testing.TB, top string) map[string]string {
	tb.Helper()
	found := map[string]string{}
	files := os.DirFS(top)
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case entry.IsDir():
			found[name] = "a folder"
		case entry.Type().IsRegular():
			data, err := fs.ReadFile(files, name)
			if err != nil {
				return err
			}
			found[name] = FileOf(string(data))
		default:
			target, err := fs.ReadLink(files, name)
			if err != nil {
				return err
			}
			found[name] = "a link to " + target
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	return found
}

// FileOf is how Tree describes a file that holds content.
func FileOf(content string) string { return "a file that holds " + content }

// WantTree checks that top holds what want, an earlier Tree of it, says.
func WantTree(tb testing.TB, top string, want map[string]string) {
	tb.Helper()
	if got := Tree(tb, top); !maps.Equal(got, want) {
		tb.Errorf("%s now holds\n%v\nwant\n%v", top, got, want)
	}
}
