package cli

import (
	"bytes"
	"net"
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
	"github.com/dsj7419/loadline/internal/install"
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

func TestDoctorConfig_FallsBackOnABadFile(t *testing.T) {
	path := writeConfig(t, `{"theme": "dark"}`)
	_, loadErr := config.Load(path, "")
	if loadErr == nil {
		t.Fatal("the config loads; want it refused")
	}

	cfg, checks := doctorConfig(SealedPlatform, path, "")

	if want := SealedPlatform.Defaults(); !reflect.DeepEqual(cfg, want) {
		t.Errorf("config = %+v, want the fallback %+v", cfg, want)
	}
	want := []doctor.Check{{
		Name:   "config",
		Status: doctor.Fail,
		Detail: loadErr.Error() + "; the checks below use the defaults",
	}}
	if !slices.Equal(checks, want) {
		t.Errorf("checks = %+v, want %+v", checks, want)
	}
}

func TestDoctorConfig_UsesAGoodFileOrTheDefaultsWithoutOne(t *testing.T) {
	loaded := config.Defaults()
	loaded.Port = 9123
	tests := []struct {
		name string
		path string
		want config.Config
	}{
		{name: "a good file", path: writeConfig(t, `{"port": 9123}`), want: loaded},
		{name: "no file", path: filepath.Join(t.TempDir(), "config.json"), want: SealedPlatform.Defaults()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, checks := doctorConfig(SealedPlatform, tt.path, "")

			if !reflect.DeepEqual(cfg, tt.want) || len(checks) != 0 {
				t.Errorf("doctorConfig = %+v, %+v; want %+v and no check", cfg, checks, tt.want)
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
			if got, _ := doctorConfig(SealedPlatform, file, t.TempDir()); got.Port != SealedPlatform.Port {
				t.Errorf("the doctor uses port %d, want the sealed %d", got.Port, SealedPlatform.Port)
			}
		})
	}
}

// closedPort returns a loopback port that nothing listens on.
func closedPort(t *testing.T) int {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		t.Fatalf("listener address %v is not TCP", l.Addr())
	}
	if err := l.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}
	return addr.Port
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
	platform.Port = closedPort(t)
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer

	code := Run(t.Context(), []string{"doctor", "--config-dir", dir}, console.IO{In: strings.NewReader(""), Out: &stdout, Err: &stderr}, platform)

	url := wire.BaseURL(platform.Port)
	want := "" +
		"✖ config: " + loadErr.Error() + "; the checks below use the defaults\n" +
		"✖ claude: not found; install Claude Code, or set claudePath in the Loadline config\n" +
		"✔ data directory: " + home + "\n" +
		"✖ token: " + filepath.Join(home, "token") + " does not exist; run loadline install\n" +
		"✖ settings " + filepath.Join(dir, "settings.json") + ": not wired: the file does not exist; run loadline install\n" +
		"✖ binary: " + filepath.FromSlash(install.InstalledPath(home)) + " does not exist; run loadline install\n" +
		"✖ server: no Loadline server answers at " + url + "; the next Claude Code session starts it, or run loadline serve\n" +
		"✖ feeds: cannot be checked while the server is down\n"
	if code != console.ExitFailure || stdout.String() != want || stderr.Len() != 0 {
		t.Errorf("doctor = %d, stderr %q, stdout:\n%s\nwant %d and:\n%s", code, stderr.String(), stdout.String(), console.ExitFailure, want)
	}
}
