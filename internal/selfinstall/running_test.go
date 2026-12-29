package selfinstall_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/exetest"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/selfinstall"
)

// askWhetherInstalled is the part of a process that prints what RunsInstalled
// says of the data directory that dataDirVar names.
const (
	askWhetherInstalled = "ask whether installed"
	dataDirVar          = "LOADLINE_INSTALL_DATA_DIR"
)

func tellWhetherInstalled() int {
	fmt.Print(selfinstall.RunsInstalled(os.Getenv(dataDirVar)))
	return 0
}

// runsInstalled is what RunsInstalled says of dataDir in the program at exe, a
// copy of the test binary.
func runsInstalled(t *testing.T, exe, dataDir string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), exe)
	cmd.Env = append(append(os.Environ(), exetest.As(t, askWhetherInstalled)...), dataDirVar+"="+dataDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("run %s: %v\n%s", exe, err, out)
	}
	return string(out)
}

func TestRunsInstalled_KnowsTheInstalledFileByAnySpelling(t *testing.T) {
	parent := t.TempDir()
	dataDir, link := filepath.Join(parent, "loadline data"), filepath.Join(parent, "link")
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fspermtest.LinkFolder(t, link, dataDir)
	exe := filepath.FromSlash(selfInstall(t, exetest.Path(t), dataDir))
	throughLink := filepath.FromSlash(selfinstall.Path(link))

	for name, tt := range map[string]struct{ exe, dataDir string }{
		"the same path":                {exe, dataDir},
		"the data directory by a link": {exe, link},
		"the program by a link":        {throughLink, dataDir},
	} {
		t.Run(name, func(t *testing.T) {
			if got := runsInstalled(t, tt.exe, tt.dataDir); got != "true" {
				t.Errorf("RunsInstalled = %s, want true", got)
			}
		})
	}
}

// Another file is another program as far as this goes, though it holds the
// same: only a comparison tells.
func TestRunsInstalled_TakesNoOtherFileForTheInstalledOne(t *testing.T) {
	same, none := t.TempDir(), t.TempDir()
	selfInstall(t, exetest.Path(t), same)
	for name, dataDir := range map[string]string{"a copy": same, "none": none} {
		if selfinstall.RunsInstalled(dataDir) {
			t.Errorf("%s installed: RunsInstalled = true, want false", name)
		}
	}
}

func TestAnotherInstalled_TellsAnotherFromNone(t *testing.T) {
	for name, tt := range map[string]struct {
		put               func(t *testing.T, dataDir string)
		another, replaces bool
	}{
		"another program": {another: true, replaces: true, put: func(t *testing.T, dataDir string) {
			t.Helper()
			selfInstall(t, writeBinary(t, "an earlier loadline"), dataDir)
		}},
		"this one": {put: func(t *testing.T, dataDir string) { t.Helper(); selfInstall(t, exetest.Path(t), dataDir) }},
		"none":     {replaces: true, put: func(*testing.T, string) {}},
	} {
		t.Run(name, func(t *testing.T) {
			dataDir := t.TempDir()
			tt.put(t, dataDir)

			another, err := selfinstall.AnotherInstalled(dataDir)
			replaces, replacesErr := selfinstall.ReplacesInstalled(dataDir)

			if another != tt.another || err != nil {
				t.Errorf("AnotherInstalled = %t, %v; want %t", another, err, tt.another)
			}
			if replaces != tt.replaces || replacesErr != nil {
				t.Errorf("ReplacesInstalled = %t, %v; want %t", replaces, replacesErr, tt.replaces)
			}
		})
	}
}
