package fspermtest

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Subst makes folder a drive, as the subst command does, until the test ends,
// and returns the root of the drive, as Q:\. The drive gets a letter that
// nothing uses. When there is none, Subst skips the test, except in CI (which
// sets CI=true), where the test must run.
func Subst(tb testing.TB, folder string) (root string) {
	tb.Helper()
	free := freeLetters(tb)
	if len(free) == 0 {
		if os.Getenv("CI") == "true" {
			tb.Fatal("no drive letter is free, and in CI this test must run")
		}
		tb.Skip("no drive letter is free")
	}

	var refusals []string
	for _, letter := range free {
		drive := letter + ":"
		// Another test can take the letter first. subst then refuses it, and
		// leaves the other's drive as it is.
		//nolint:gosec // G204: a letter, and the test's own temporary folder
		out, err := exec.CommandContext(tb.Context(), "subst", drive, folder).CombinedOutput()
		if err != nil {
			refusals = append(refusals, drive+" "+err.Error()+" "+strings.TrimSpace(string(out)))
			continue
		}
		tb.Cleanup(func() {
			//nolint:gosec,noctx // G204: the letter given above; the test's own context has ended by now
			if out, err := exec.Command("subst", drive, "/d").CombinedOutput(); err != nil {
				tb.Errorf("subst %s /d: %v %s", drive, err, out)
			}
		})
		return drive + `\`
	}
	tb.Fatalf("subst gave %s none of the free letters:\n%s", folder, strings.Join(refusals, "\n"))
	return ""
}

// freeLetters returns the drive letters from D on that name no drive now, nor
// a network drive that Windows connects again once it is used. The last come
// first, as Windows gives new disks the first.
func freeLetters(tb testing.TB) []string {
	tb.Helper()
	inUse, err := windows.GetLogicalDrives()
	if err != nil {
		tb.Fatalf("list the drives: %v", err)
	}
	remembered := networkLetters(tb)

	var free []string
	for letter := 'Z'; letter >= 'D'; letter-- {
		if inUse&(1<<(letter-'A')) == 0 && !slices.Contains(remembered, string(letter)) {
			free = append(free, string(letter))
		}
	}
	return free
}

// networkLetters returns the letters of the network drives the user has
// Windows remember, whether they are connected or not.
func networkLetters(tb testing.TB) []string {
	tb.Helper()
	key, err := registry.OpenKey(registry.CURRENT_USER, "Network", registry.ENUMERATE_SUB_KEYS)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		tb.Fatalf("read the network drives: %v", err)
	}
	defer func() { _ = key.Close() }()
	names, err := key.ReadSubKeyNames(-1)
	if err != nil {
		tb.Fatalf("read the network drives: %v", err)
	}
	for i, name := range names {
		names[i] = strings.ToUpper(name)
	}
	return names
}
