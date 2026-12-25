package cli

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/hermetictest"
)

// unsealedLoad and unsealedDefault are where the config comes from outside the
// tests, as it was before TestMain sealed the run.
var unsealedLoad, unsealedDefault = loadConfigFile, defaultConfig

func TestConfigSources_AreTheConfigPackages(t *testing.T) {
	want := config.Defaults()
	if got := unsealedDefault(); !reflect.DeepEqual(got, want) {
		t.Errorf("a config that cannot be loaded gives %+v, want the defaults %+v", got, want)
	}
	if got, err := unsealedLoad(filepath.Join(t.TempDir(), "config.json"), ""); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("a missing config gives %+v and %v, want the defaults %+v", got, err, want)
	}
}

// sealedDefaults is what a missing config file gives in the tests.
func sealedDefaults() config.Config {
	defaults := config.Defaults()
	defaults.Port = defaultConfig().Port
	return defaults
}

// On the default port the tests would find the server of whoever runs them.
// Nothing is asked here: the test only reads which port a command would use.
func TestMain_KeepsEveryCommandOffTheDefaultPort(t *testing.T) {
	paths, err := config.DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := config.Load(paths.ConfigFile, "")
	if err != nil {
		t.Fatal(err)
	}
	if sealed.Port == config.Defaults().Port {
		t.Fatalf("the sealed config names the default port %d", sealed.Port)
	}
	for name, file := range map[string]string{
		"no file":                    filepath.Join(t.TempDir(), "config.json"),
		"a file without a port":      writeConfig(t, `{}`),
		"the default port":           writeConfig(t, `{"port":8289}`),
		"a file that cannot be read": t.TempDir(),
		"a refused file":             writeConfig(t, `{"port":8289,"accounts":[{"configDir":"~/.claude","label":"a\u200bb"}]}`),
	} {
		t.Run(name, func(t *testing.T) {
			if got := loadConfig(config.Paths{ConfigFile: file}, t.TempDir()); got.Port != sealed.Port {
				t.Errorf("a hook uses port %d, want the sealed %d", got.Port, sealed.Port)
			}
			if got, _ := doctorConfig(file, t.TempDir()); got.Port != sealed.Port {
				t.Errorf("the doctor uses port %d, want the sealed %d", got.Port, sealed.Port)
			}
			if got, err := loadConfigFile(file, t.TempDir()); err == nil && got.Port != sealed.Port {
				t.Errorf("a command uses port %d, want the sealed %d", got.Port, sealed.Port)
			}
		})
	}
	if got := defaultConfig().ClaudePath; got != hermetictest.Claude(t) {
		t.Errorf("a config that cannot be loaded names the claude %q, want the stand-in", got)
	}
}
