package config_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
)

// TestPlatform_Defaults checks that a platform's defaults are the ordinary
// defaults with its own port.
func TestPlatform_Defaults(t *testing.T) {
	platform := config.Platform{Port: 8289, Paths: config.DefaultPaths}

	got := platform.Defaults()

	want := config.Config{
		Port:            8289,
		OpenOnStart:     config.OpenOncePerLogin,
		Browser:         "auto",
		AppWindow:       true,
		BrowserProfile:  config.ProfileDedicated,
		IdleExitMinutes: 30,
		RetentionDays:   30,
		Alerts:          config.AlertSettings{WeeklyPct: 90, ContextPct: 85, NeedsYouSeconds: 20},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Defaults() = %+v, want %+v", got, want)
	}
}

// TestLoad_AConfigWithNoPortLeavesItToThePlatform checks that a config file
// without a port does not bake one in: Load leaves the port unset, for the
// platform to supply. A command that is given no platform then reaches no port
// of its own, never the one a developer's own server listens on.
func TestLoad_AConfigWithNoPortLeavesItToThePlatform(t *testing.T) {
	for name, contents := range map[string]string{
		"empty object":         `{}`,
		"only another key":     `{"openOnStart":"never"}`,
		"accounts but no port": `{"accounts":[{"configDir":"` + abs(".claude") + `"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.Load(writeConfig(t, contents), home)
			if err != nil {
				t.Fatalf("Load(%s): %v", contents, err)
			}
			if cfg.Port != 0 {
				t.Errorf("Load(%s) port = %d, want it left unset for the platform", contents, cfg.Port)
			}
		})
	}
}

// TestLoad_AnExplicitPortZeroIsStillAnError checks that a config that names
// port 0 is refused, told apart from one that names no port at all.
func TestLoad_AnExplicitPortZeroIsStillAnError(t *testing.T) {
	if _, err := config.Load(writeConfig(t, `{"port":0}`), home); err == nil {
		t.Error(`Load accepted {"port":0}, want it refused as outside 1024-65535`)
	}
}

// platform is a platform with a port that none of the configs below names.
var platform = config.Platform{Port: 18290, Paths: config.DefaultPaths}

func TestPlatform_LoadKeepsAPortTheFileNames(t *testing.T) {
	path := writeConfig(t, `{"port":9123}`)

	if got, err := platform.Load(path, home); err != nil || got.Port != 9123 {
		t.Errorf("Load = port %d, %v; want port 9123 from the file", got.Port, err)
	}
	if got := platform.LoadOrDefaults(path, home); got.Port != 9123 {
		t.Errorf("LoadOrDefaults = port %d, want 9123 from the file", got.Port)
	}
}

// Every other setting is the file's or its default, as from Load itself.
func TestPlatform_LoadFillsInAPortTheFileDoesNotName(t *testing.T) {
	for name, path := range map[string]string{
		"no file":             filepath.Join(t.TempDir(), "absent", "config.json"),
		"a file without one":  writeConfig(t, `{}`),
		"another setting set": writeConfig(t, `{"retentionDays":7}`),
	} {
		t.Run(name, func(t *testing.T) {
			want, err := config.Load(path, home)
			if err != nil {
				t.Fatalf("config.Load: %v", err)
			}
			want.Port = platform.Port

			got, err := platform.Load(path, home)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("Load = %+v, %v; want %+v", got, err, want)
			}
			if got := platform.LoadOrDefaults(path, home); !reflect.DeepEqual(got, want) {
				t.Errorf("LoadOrDefaults = %+v, want %+v", got, want)
			}
		})
	}
}

func TestPlatform_AConfigThatDoesNotLoad(t *testing.T) {
	for name, path := range map[string]string{
		"truncated":             writeConfig(t, `{"port":`),
		"an unknown key":        writeConfig(t, `{"theme":"dark"}`),
		"a port too low":        writeConfig(t, `{"port":80}`),
		"not an object":         writeConfig(t, `[]`),
		"an empty file":         writeConfig(t, ``),
		"trailing values":       writeConfig(t, `{"port":18299} {}`),
		"a relative dir":        writeConfig(t, `{"accounts":[{"configDir":".claude-b"}]}`),
		"a refused label":       writeConfig(t, `{"accounts":[{"configDir":"~/.claude","label":"a\u200bb"}]}`),
		"it cannot be read":     t.TempDir(),
		"a port beside a fault": writeConfig(t, `{"port":18299,"retentionDays":0}`),
	} {
		t.Run(name, func(t *testing.T) {
			_, want := config.Load(path, home)
			if want == nil {
				t.Fatal("the config loads; want it refused")
			}

			got, err := platform.Load(path, home)
			if err == nil || err.Error() != want.Error() || !reflect.DeepEqual(got, config.Config{}) {
				t.Errorf("Load = %+v, %v; want no config and the error %v", got, err, want)
			}
			if got := platform.LoadOrDefaults(path, home); !reflect.DeepEqual(got, platform.Defaults()) {
				t.Errorf("LoadOrDefaults = %+v, want the defaults %+v", got, platform.Defaults())
			}
		})
	}
}
