package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/domain"
)

// FuzzLoad reads a config file that holds arbitrary bytes. It gives a config
// or an error, never both, and a config it gives keeps every bound the
// documentation gives: the server can start from whatever Load accepts.
func FuzzLoad(f *testing.F) {
	for _, seed := range loadSeeds {
		f.Add([]byte(seed))
	}
	fuzzHome := filepath.Join(f.TempDir(), "home")
	path := filepath.Join(f.TempDir(), "config.json")

	f.Fuzz(func(t *testing.T, data []byte) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}

		cfg, err := config.Load(path, fuzzHome)
		if err != nil {
			if !reflect.DeepEqual(cfg, config.Config{}) {
				t.Errorf("Load gave %+v with the error %v", cfg, err)
			}
			return
		}
		checkBounds(t, cfg, fuzzHome)
	})
}

// loadSeeds are config files that Load accepts and that it refuses.
var loadSeeds = []string{
	`{}`,
	`{"port":8300,"openOnStart":"always","browser":"brave","appWindow":false,"browserProfile":"default","idleExitMinutes":0,` +
		`"retentionDays":7,"claudePath":"/usr/local/bin/claude",` +
		`"alerts":{"weeklyPct":75,"contextPct":100,"needsYouSeconds":1},` +
		`"accounts":[{"configDir":"~/.claude","label":"Main","plan":"Ultra","dailyBudgetUSD":25,` +
		`"credits":[{"usd":20,"addedAt":"2026-11-21T12:00:00-08:00"}]},{"configDir":"~/.claude-b"}]}`,
	`{"accounts":[{"configDir":"~/a","plan":" Ultra "}]}`,
	`{"accounts":[{"configDir":"~/a","plan":"` + strings.Repeat("x", 40) + `"}]}`,
	"\xef\xbb\xbf{\"port\":1024}",
	`{"port":80}`, `{"port":65536}`, `{"openOnStart":"sometimes"}`, `{"browser":" "}`, `{"browserProfile":"work"}`,
	`{"idleExitMinutes":-1}`, `{"retentionDays":0}`, `{"alerts":{"weeklyPct":100.5}}`,
	`{"accounts":[{"configDir":"relative"}]}`, `{"accounts":[{"configDir":"~/a"},{"configDir":"~/a/"}]}`,
	`{"accounts":[{"configDir":"~/a","credits":[{"usd":0,"addedAt":"2026-11-21T12:00:00Z"}]}]}`,
	`{"accounts":[{"configDir":"~/a","credits":[{"usd":1,"addedAt":"0000-01-01T00:00:00+01:00"}]}]}`,
	`{"Port":9000,"PORT":9001}`, `{"unknown":1}`, `{} {}`, `[]`, `null`, ``,
	`{"accounts":[{"configDir":"~/a","label":"A","purpose":" Client work "},{"configDir":"~/b","label":"a"},{"configDir":"~/c","label":"C"}],` +
		`"projects":[{"path":"~/code/**","account":" c "},{"path":"~/code/*/x?","account":"C"}]}`,
	`{"accounts":[{"configDir":"~/a","purpose":"` + strings.Repeat("x", 41) + `"}]}`,
	`{"accounts":[{"configDir":"~/a","label":"a\u202eb"}]}`, `{"accounts":[{"configDir":"~/a","purpose":"a\u2028b"}]}`,
	`{"accounts":[{"configDir":"~/a","label":"A"},{"configDir":"~/b","label":"a"}],"projects":[{"path":"~/x","account":"A"}]}`,
	`{"accounts":[{"configDir":"~/a","label":"A"}],"projects":[{"path":"~/x","account":"A"},{"path":"~/x/**","account":"A"}]}`,
	`{"accounts":[{"configDir":"~/a","label":"a\u200db","purpose":"a\u200cb"},{"configDir":"~/b","label":"AB"}],"projects":[{"path":"~/x","account":"ab"}]}`,
	`{"projects":[{"path":"~/x","account":"A"}]}`, `{"projects":[{"path":"x","account":""}]}`, `{"projects":[null]}`, `{"projects":null}`,
	`{"port":80,"claudePath":3,"Accounts":[{"configDir":"~/a","label":"A"}],"PROJECTS":[{"path":"~/../x","account":"A"}]}`,
	`{"port":80,"accounts":[{"configDir":"~/a","label":"A"}],"projects":[{"path":"~/x","account":"A"}]}`,
	`{"accounts":[{"configDir":"~/a","label":"A"},{"configDir":"~/b"}],"accounts":[{"configDir":"~/c"}],"projects":[{"path":"~/x","account":"a"}]}`,
	`{"accounts":[{"configDir":"~/a","label":"A"}],"projects":[{"path":"~/x","account":"A"}],"projects":[{"path":"~/y"}],"projects":null}`,
	`{"accounts":[{"configDir":"~/a","credits":[{"usd":1,"addedAt":"2026-11-21T12:00:00Z"}],"credits":[{"usd":2}]}]}`,
	`{"accounts":[{"configDir":"~/a /. ./","label":"A"}],"projects":[{"path":"~/x` + "\xfc" + `","account":"A"}]}`,
	`{"accounts":[{"configDir":"~/a /","credits":{}},5],"projects":{}}`, `{"claudePath":"claude","claudePath":null}`,
}

// FuzzLoadAccountMap reads a config file that holds arbitrary bytes. It gives
// the map or an error, never both, and a map it gives is one that ProjectMap
// takes and that holds the accounts and the projects Load reads, whenever
// Load reads the file. Load's error is the warning.
func FuzzLoadAccountMap(f *testing.F) {
	for _, seed := range loadSeeds {
		f.Add([]byte(seed))
	}
	fuzzHome := filepath.Join(f.TempDir(), "home")
	path := filepath.Join(f.TempDir(), "config.json")

	f.Fuzz(func(t *testing.T, data []byte) {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		loaded, loadErr := config.Load(path, fuzzHome)

		cfg, warning, err := config.LoadAccountMap(path, fuzzHome)
		if err != nil {
			if warning != nil || !reflect.DeepEqual(cfg, config.Config{}) {
				t.Errorf("LoadAccountMap gave %+v and the warning %v with the error %v", cfg, warning, err)
			}
			if loadErr == nil {
				t.Errorf("LoadAccountMap refuses a file that Load reads: %v", err)
			}
			return
		}
		if _, err := cfg.ProjectMap(fuzzHome); err != nil {
			t.Errorf("ProjectMap refuses a map that LoadAccountMap gave: %v", err)
		}
		if fmt.Sprint(warning) != fmt.Sprint(loadErr) {
			t.Errorf("LoadAccountMap warns %v, want Load's error, %v", warning, loadErr)
		}
		want := config.Defaults()
		want.Accounts, want.Projects, want.ClaudePath = cfg.Accounts, cfg.Projects, cfg.ClaudePath
		if loadErr == nil {
			want.Accounts, want.Projects, want.ClaudePath = loaded.Accounts, loaded.Projects, loaded.ClaudePath
		}
		if !reflect.DeepEqual(cfg, want) {
			t.Errorf("LoadAccountMap = %+v, want %+v", cfg, want)
		}
		checkBounds(t, cfg, fuzzHome)
	})
}

// checkBounds fails the test for each documented bound cfg, loaded against
// homeDir, breaks.
func checkBounds(t *testing.T, cfg config.Config, homeDir string) {
	t.Helper()
	// Zero means the file named no port, which is left to the platform; any
	// port the file did name is in range.
	if cfg.Port != 0 && config.ValidatePort(cfg.Port) != nil {
		t.Errorf("port %d is outside 1024-65535", cfg.Port)
	}
	if !slices.Contains([]config.OpenMode{config.OpenOncePerLogin, config.OpenAlways, config.OpenNever}, cfg.OpenOnStart) {
		t.Errorf("openOnStart %q is no mode Loadline knows", cfg.OpenOnStart)
	}
	if strings.TrimSpace(cfg.Browser) == "" {
		t.Error("browser is empty")
	}
	if !slices.Contains([]config.ProfileMode{config.ProfileDedicated, config.ProfileDefault}, cfg.BrowserProfile) {
		t.Errorf("browserProfile %q is no mode Loadline knows", cfg.BrowserProfile)
	}
	if cfg.IdleExitMinutes < 0 || cfg.RetentionDays < 1 {
		t.Errorf("idleExitMinutes %d or retentionDays %d is out of range", cfg.IdleExitMinutes, cfg.RetentionDays)
	}
	alerts := cfg.Alerts
	if !(alerts.WeeklyPct >= 0 && alerts.WeeklyPct <= 100) || !(alerts.ContextPct >= 0 && alerts.ContextPct <= 100) ||
		alerts.NeedsYouSeconds < 1 {
		t.Errorf("alerts %+v are out of range", alerts)
	}
	if _, err := cfg.ProjectMap(homeDir); err != nil {
		t.Errorf("the projects %+v make no map: %v", cfg.Projects, err)
	}
	dirs := make(map[domain.ConfigDir]bool, len(cfg.Accounts))
	for _, account := range cfg.Accounts {
		dir := account.Dir(homeDir)
		if !filepath.IsAbs(string(dir)) || dirs[dir] {
			t.Errorf("account %+v has the config dir %q, want one absolute and its own", account, dir)
		}
		dirs[dir] = true
		if folder := account.Folder(homeDir); !filepath.IsAbs(folder) || config.ResolveConfigDir(folder, homeDir) != dir {
			t.Errorf("account %+v has the folder %q, want one absolute whose key is %q", account, folder, dir)
		}
		if account.Plan != strings.TrimSpace(account.Plan) || utf8.RuneCountInString(account.Plan) > 32 {
			t.Errorf("account %+v has the plan %q, want one trimmed and at most 32 characters", account, account.Plan)
		}
		checkName(t, "label", account.Label, 32)
		checkName(t, "purpose", account.Purpose, 40)
		if !(account.DailyBudgetUSD >= 0) {
			t.Errorf("account %+v has the daily budget %v", account, account.DailyBudgetUSD)
		}
		for _, grant := range account.Credits {
			if !(grant.USD > 0) || grant.AddedAt.IsZero() {
				t.Errorf("account %+v has the credit grant %+v", account, grant)
			}
		}
	}
}

// checkName fails the test unless name, an account's key, is trimmed, at most
// limit characters long, and without an invisible character.
func checkName(t *testing.T, key, name string, limit int) {
	t.Helper()
	invisible := func(r rune) bool {
		return r != 0x200c && r != 0x200d && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp)
	}
	if name != strings.TrimSpace(name) || utf8.RuneCountInString(name) > limit || strings.ContainsFunc(name, invisible) {
		t.Errorf("an account has the %s %q, want one trimmed, visible and at most %d characters", key, name, limit)
	}
}
