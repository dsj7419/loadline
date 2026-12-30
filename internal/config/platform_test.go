package config_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
)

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
	if got, guessed, err := platform.LoadOrDefaults(path, home); err != nil || got.Port != 9123 || guessed {
		t.Errorf("LoadOrDefaults = port %d, guessed %t, %v; want port 9123 from the file", got.Port, guessed, err)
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
			if got, guessed, err := platform.LoadOrDefaults(path, home); err != nil || guessed || !reflect.DeepEqual(got, want) {
				t.Errorf("LoadOrDefaults = %+v, guessed %t, %v; want %+v", got, guessed, err, want)
			}
		})
	}
}

// A fault elsewhere in the file leaves it the port it names, where a server may
// be running since before the fault. Of a port it names twice, neither counts.
func TestPlatform_AConfigThatDoesNotLoad(t *testing.T) {
	for name, tc := range map[string]struct {
		path string
		port int // 0 for the platform's, which is then a guess
	}{
		"truncated":                    {path: writeConfig(t, `{"port":`)},
		"truncated after the port":     {path: writeConfig(t, `{"port":18299,"projects":[`)},
		"a comma too many":             {path: writeConfig(t, `{"port":18299,}`)},
		"an unknown key":               {path: writeConfig(t, `{"theme":"dark"}`)},
		"a port too low":               {path: writeConfig(t, `{"port":80}`)},
		"port 0":                       {path: writeConfig(t, `{"port":0}`)},
		"a port too high":              {path: writeConfig(t, `{"port":65536}`)},
		"a port in quotes":             {path: writeConfig(t, `{"port":"18299"}`)},
		"a port with a fraction":       {path: writeConfig(t, `{"port":18299.5}`)},
		"a null port beside a fault":   {path: writeConfig(t, `{"port":null,"retentionDays":0}`)},
		"not an object":                {path: writeConfig(t, `[]`)},
		"a port in a list":             {path: writeConfig(t, `[{"port":18299}]`)},
		"a port under another key":     {path: writeConfig(t, `{"alerts":{"port":18299}}`)},
		"an empty file":                {path: writeConfig(t, ``)},
		"trailing values":              {path: writeConfig(t, `{"port":18299} {}`)},
		"a relative dir":               {path: writeConfig(t, `{"accounts":[{"configDir":".claude-b"}]}`)},
		"a refused label":              {path: writeConfig(t, `{"accounts":[{"configDir":"~/.claude","label":"a\u200bb"}]}`)},
		"it cannot be read":            {path: t.TempDir()},
		"two ports beside a fault":     {path: writeConfig(t, `{"port":18299,"port":18298,"retentionDays":0}`)},
		"two ports in two cases":       {path: writeConfig(t, `{"port":18299,"Port":18299,"retentionDays":0}`)},
		"a port beside a fault":        {path: writeConfig(t, `{"port":18299,"retentionDays":0}`), port: 18299},
		"a port after a fault":         {path: writeConfig(t, `{"retentionDays":0,"port":18299}`), port: 18299},
		"a port beside an unknown key": {path: writeConfig(t, `{"theme":"dark","port":18299}`), port: 18299},
		"a port after a wrong type":    {path: writeConfig(t, `{"projects":"~/work","port":18299}`), port: 18299},
		"a port beside a project that names no account": {
			path: writeConfig(t, `{"port":18299,"projects":[{"path":"~/work/harbor-api","account":"Main"}]}`), port: 18299,
		},
		"a port beside two lists of accounts": {
			path: writeConfig(t, `{"accounts":[],"port":18299,"accounts":[{"configDir":"work"}]}`), port: 18299,
		},
		"a port after a byte-order mark": {path: writeConfig(t, "\xef\xbb\xbf"+`{"port":18299,"retentionDays":0}`), port: 18299},
		"the lowest port":                {path: writeConfig(t, `{"port":1024,"retentionDays":0}`), port: 1024},
		"the highest port":               {path: writeConfig(t, `{"port":65535,"retentionDays":0}`), port: 65535},
	} {
		t.Run(name, func(t *testing.T) {
			_, wantErr := config.Load(tc.path, home)
			if wantErr == nil {
				t.Fatal("the config loads; want it refused")
			}

			got, err := platform.Load(tc.path, home)
			if err == nil || err.Error() != wantErr.Error() || !reflect.DeepEqual(got, config.Config{}) {
				t.Errorf("Load = %+v, %v; want no config and the error %v", got, err, wantErr)
			}

			want, wantGuessed := config.Defaults(), tc.port == 0
			want.Port = tc.port
			if wantGuessed {
				want.Port = platform.Port
			}
			got, guessed, err := platform.LoadOrDefaults(tc.path, home)
			if err == nil || err.Error() != wantErr.Error() || guessed != wantGuessed || !reflect.DeepEqual(got, want) {
				t.Errorf("LoadOrDefaults = %+v, guessed %t, %v; want %+v, guessed %t, %v", got, guessed, err, want, wantGuessed, wantErr)
			}
		})
	}
}
