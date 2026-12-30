package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/console"
	"github.com/dsj7419/loadline/internal/doctor"
	"github.com/dsj7419/loadline/internal/fsperm"
	"github.com/dsj7419/loadline/internal/porttest"
	"github.com/dsj7419/loadline/internal/selfinstall"
	"github.com/dsj7419/loadline/internal/wire"
)

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// UntilPutRight is what the config check says of the commands that take no
// config that does not load.
const UntilPutRight = "; until the config is put right, no server starts, loadline install and loadline token rotate fail, " +
	"and loadline stop needs --port; "

func TestDoctorConfig_FallsBackOnABadFile(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		port     int
		guessed  bool
		says     string
	}{
		{
			name: "without a port", contents: `{"theme": "dark"}`,
			port: SealedPlatform.Port, guessed: true, says: UntilPutRight + "the checks below use the defaults",
		},
		{
			name: "with a port", contents: `{"theme": "dark", "port": 9123}`,
			port: 9123, says: UntilPutRight + "the checks below use its port, 9123, and the defaults for the rest",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, tt.contents)
			_, loadErr := config.Load(path, "")
			if loadErr == nil {
				t.Fatal("the config loads; want it refused")
			}

			cfg, guessed, checks := doctorConfig(SealedPlatform, config.Paths{ConfigFile: path}, "")

			fallback := config.Defaults()
			fallback.Port = tt.port
			if !reflect.DeepEqual(cfg, fallback) || guessed != tt.guessed {
				t.Errorf("config = %+v, port guessed %t; want the fallback %+v, %t", cfg, guessed, fallback, tt.guessed)
			}
			want := []doctor.Check{{Name: "config", Status: doctor.Fail, Detail: loadErr.Error() + tt.says}}
			if !slices.Equal(checks, want) {
				t.Errorf("checks = %+v, want %+v", checks, want)
			}
		})
	}
}

func TestDoctorConfig_UsesAGoodFileOrTheDefaultsWithoutOne(t *testing.T) {
	tests := []struct {
		name string
		path string
		port int
	}{
		{name: "a good file", path: writeConfig(t, `{"port": 9123}`), port: 9123},
		{name: "no file", path: filepath.Join(t.TempDir(), "config.json"), port: SealedPlatform.Port},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, guessed, checks := doctorConfig(SealedPlatform, config.Paths{ConfigFile: tt.path}, "")

			want := config.Defaults()
			want.Port = tt.port
			if !reflect.DeepEqual(cfg, want) || guessed || len(checks) != 0 {
				t.Errorf("doctorConfig = %+v, port guessed %t, %+v; want %+v, no guess and no check", cfg, guessed, checks, want)
			}
		})
	}
}

// On the sealed platform's port the tests reach a server nothing runs, never a
// developer's own.
func TestDoctorConfig_StaysOffTheDefaultPort(t *testing.T) {
	for name, file := range map[string]string{
		"no file":                    filepath.Join(t.TempDir(), "config.json"),
		"a file without a port":      writeConfig(t, `{}`),
		"a file that cannot be read": t.TempDir(),
		"a refused file":             writeConfig(t, `{"accounts":[{"configDir":"~/.claude","label":"a\u200bb"}]}`),
	} {
		t.Run(name, func(t *testing.T) {
			if got, _, _ := doctorConfig(SealedPlatform, config.Paths{ConfigFile: file}, t.TempDir()); got.Port != SealedPlatform.Port {
				t.Errorf("the doctor uses port %d, want the sealed %d", got.Port, SealedPlatform.Port)
			}
		})
	}
}

func TestDoctor_ABadConfigFailsAndTheOtherChecksUseTheFallback(t *testing.T) {
	home := t.TempDir()
	t.Setenv("LOADLINE_HOME", home)
	// No claude on PATH: the fallback names none, so the claude check finds
	// none and runs no stand-in, as a run with the real claude gone would.
	t.Setenv("PATH", t.TempDir())
	configFile := filepath.Join(home, "config.json")
	if err := os.WriteFile(configFile, []byte(`{"theme": "dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// Whatever the temporary folder passes down on this machine, home admits
	// only the user, as a data directory Loadline made does.
	if err := fsperm.Private(home); err != nil {
		t.Fatal(err)
	}
	_, loadErr := config.Load(configFile, "")
	if loadErr == nil {
		t.Fatal("the config loads; want it refused")
	}
	// A platform on a port nothing listens on, so the run touches no real
	// server; its files follow LOADLINE_HOME to the private home above.
	platform := SealedPlatform
	platform.Port = porttest.Free(t)
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Run(t.Context(), []string{"doctor", "--config-dir", dir}, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, platform)

	url := wire.BaseURL(platform.Port)
	want := "" +
		"✖ config: " + loadErr.Error() + UntilPutRight + "the checks below use the defaults\n" +
		"✖ claude: not found; install Claude Code, or set claudePath in the Loadline config\n" +
		"✔ data directory: " + home + "\n" +
		"✖ token: " + filepath.Join(home, "token") + " does not exist; run loadline install\n" +
		"✖ settings " + filepath.Join(dir, "settings.json") + ": not wired: the file does not exist; run loadline install\n" +
		"✖ binary: " + filepath.FromSlash(selfinstall.Path(home)) + " does not exist; run loadline install\n" +
		"✖ server: no Loadline server answers at " + url + "; no server starts until the config is put right\n" +
		"✖ feeds: cannot be checked while the server is down\n"
	if code != console.ExitFailure || stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("doctor = %d, stderr %q, stdout:\n%s\nwant %d and:\n%s", code, stderr.String(), stdout.String(), console.ExitFailure, want)
	}
}
