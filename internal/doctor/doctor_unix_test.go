//go:build !windows

package doctor_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/doctor"
	"github.com/dsj7419/loadline/internal/fsperm/fspermtest"
	"github.com/dsj7419/loadline/internal/pathtest"
)

// The system counts a relative link from the folder that really holds it. So
// below a linked home folder, .. is the folder above the one the home folder
// leads to, and not the one above its name.
func TestSymlinked_FollowsARelativeLinkBelowALinkedFolder(t *testing.T) {
	w := newWorld(t)
	root := t.TempDir()
	home := filepath.Join(root, "home")
	linkFolder(t, home, filepath.Join(root, "dotfiles", "deep", "home"))
	claude := filepath.Join(root, "dotfiles", "deep", "claude-config")
	if err := os.Mkdir(claude, 0o700); err != nil {
		t.Fatal(err)
	}
	configDir := filepath.Join(home, ".claude")
	fspermtest.Symlink(t, configDir, filepath.Join("..", "claude-config"))
	settings := filepath.Join(configDir, "settings.json")
	w.install(settings, `{}`, claudeshell.Bash)
	w.deps.SettingsFiles = []string{settings}
	resolved := pathtest.RealDir(t, claude)

	got := w.run()

	assertChecks(t, settingsChecks(t, got), []doctor.Check{
		{Name: "settings " + settings, Status: doctor.OK, Detail: "wired"},
		{
			Name:   "token in " + settings,
			Status: doctor.Warn,
			Detail: "its folder " + configDir + " is a link to " + resolved + ", so install writes the ingest token into " +
				filepath.Join(resolved, "settings.json") + "; keep that folder out of any repository you share",
		},
	})
}

// Claude Code rewrites settings.json when the user changes a setting in it,
// and the mode it leaves is its own choice. The file holds the ingest token.
func TestDoctor_SettingsOthersCanReadWarn(t *testing.T) {
	w := newWorld(t)
	if err := os.Chmod(w.settings, 0o644); err != nil {
		t.Fatal(err)
	}

	got := w.run()

	assertChecks(t, settingsChecks(t, got), []doctor.Check{
		{Name: "settings " + w.settings, Status: doctor.OK, Detail: "wired"},
		{
			Name:   "token in " + w.settings,
			Status: doctor.Warn,
			Detail: "its mode 0644 lets group and others in, and it holds the ingest token; " +
				"a rewrite by Claude Code can leave it so; run chmod go-rwx '" + w.settings +
				"', then loadline token rotate with the same --config-dir flags as install, " +
				"since whoever it let in may have read the token",
		},
	})
}

// On macOS and Linux the hooks and launchers run the installed binary as the
// user, so a copy that has lost its execute bit cannot be run and the binary
// check fails.
func TestDoctor_NonExecutableBinaryFails(t *testing.T) {
	w := newWorld(t)
	if err := os.Chmod(filepath.FromSlash(w.exe), 0o600); err != nil {
		t.Fatal(err)
	}

	got := w.run()

	assertChecks(t, named(got, "binary"), []doctor.Check{{
		Name:   "binary",
		Status: doctor.Fail,
		Detail: filepath.FromSlash(w.exe) + " is not executable; run loadline install",
	}})
}
