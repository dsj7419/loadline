package filetest

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/batchfile"
	"github.com/dsj7419/loadline/internal/skiptest"
)

// Batch makes path a batch file that runs command, and the folder it is in. It
// skips the test where NeedsBatch does.
func Batch(tb testing.TB, path, command string) {
	tb.Helper()
	NeedsBatch(tb)
	if err := errors.Join(
		os.MkdirAll(filepath.Dir(path), 0o700),
		os.WriteFile(path, []byte("@echo off\r\n"+command+"\r\n"), 0o700), //nolint:gosec // G306: a batch file the test runs
	); err != nil {
		tb.Fatal(err)
	}
}

// NeedsBatch skips the test where Loadline refuses every batch file in the
// temporary folder, as cmd.exe acts on a character of its path, such as an &.
func NeedsBatch(tb testing.TB) {
	tb.Helper()
	if char, found := batchfile.First(os.TempDir(), batchfile.ActsOn); found {
		skiptest.OutsideCI(tb, "no batch file runs in the temporary folder, with the %q in its path", char)
	}
}

// FromBatch returns the name by which the batch file at batch reaches the file
// at path, from its own folder. cmd.exe reads a batch file in the console's
// code page, where a letter beyond ASCII in a path, as in the temporary folder
// of a user with such a name, is another one. From another drive only the path
// itself leads to the file.
func FromBatch(batch, path string) string {
	fromFolder, err := filepath.Rel(filepath.Dir(batch), path)
	if err != nil {
		return path
	}
	return `%~dp0` + fromFolder
}
