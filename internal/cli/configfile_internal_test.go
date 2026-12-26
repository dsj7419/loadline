package cli

import (
	"path/filepath"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
)

// sealedDefaults is what a command uses when it cannot load the config file:
// the sealed platform's defaults.
func sealedDefaults() config.Config { return SealedPlatform.Defaults() }

// On the sealed platform's port the tests reach a server nothing runs, never a
// developer's own. This checks that every way a command reads the port lands on the
// platform's port when the file names none, cannot be read, or is refused.
func TestConfigSources_StayOffTheDefaultPort(t *testing.T) {
	sealedPort := SealedPlatform.Port
	for name, file := range map[string]string{
		"no file":                    filepath.Join(t.TempDir(), "config.json"),
		"a file without a port":      writeConfig(t, `{}`),
		"a file that cannot be read": t.TempDir(),
		"a refused file":             writeConfig(t, `{"accounts":[{"configDir":"~/.claude","label":"a\u200bb"}]}`),
	} {
		t.Run(name, func(t *testing.T) {
			if got := configOrDefaults(SealedPlatform, file, t.TempDir()); got.Port != sealedPort {
				t.Errorf("the hooks use port %d, want the sealed %d", got.Port, sealedPort)
			}
			if got, _ := doctorConfig(SealedPlatform, file, t.TempDir()); got.Port != sealedPort {
				t.Errorf("the doctor uses port %d, want the sealed %d", got.Port, sealedPort)
			}
			if got, err := loadConfig(sealedPort, file, t.TempDir()); err == nil && got.Port != sealedPort {
				t.Errorf("a command uses port %d, want the sealed %d", got.Port, sealedPort)
			}
		})
	}
}

// A config that names a usable port is read as it stands: the platform's
// default fills in only an absent one.
func TestLoadConfig_KeepsAPortTheFileNames(t *testing.T) {
	file := writeConfig(t, `{"port":9123}`)
	if got, err := loadConfig(SealedPlatform.Port, file, t.TempDir()); err != nil || got.Port != 9123 {
		t.Errorf("loadConfig = %d, %v; want port 9123 from the file", got.Port, err)
	}
}
