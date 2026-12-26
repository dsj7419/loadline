package config_test

import (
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
