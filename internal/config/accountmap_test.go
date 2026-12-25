package config_test

import (
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/projectmap"
)

// rooted puts a path that begins with a slash on drive D: on Windows, where
// it is not absolute without a drive.
func rooted(path string) string {
	if runtime.GOOS == "windows" {
		return "D:" + path
	}
	return path
}

// project returns one entry of the config's projects.
func project(t *testing.T, path, account string) string {
	t.Helper()
	return `{"path":` + q(t, path) + `,"account":` + q(t, account) + `}`
}

// fiveAccounts are two accounts with labels of their own, two that share one
// but for its case, and one without a label.
const fiveAccounts = `"accounts":[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-work","label":"Work"},` +
	`{"configDir":"~/.claude-c","label":"Twin"},{"configDir":"~/.claude-d","label":"twin"},{"configDir":"~/.claude-e"}]`

// withProjects returns a config of fiveAccounts and projects.
func withProjects(projects ...string) string {
	return `{` + fiveAccounts + `,"projects":[` + strings.Join(projects, ",") + `]}`
}

func TestLoad_Projects(t *testing.T) {
	type row struct{ name, path, account string }
	rows := []row{
		{"an absolute path", rooted("/work/harbor-api"), "Main"},
		{"wildcards", rooted("/work/*/api-?/**"), "Main"},
		{"a folder in the home directory", "~/code/work/**", "Work"},
		{"the home directory", "~/", "Main"},
		{"a label in another case", rooted("/work/**"), "wORK"},
		{"a name that begins with a dot", rooted("/work/.config"), "Main"},
		{"a dot and a blank within a name", rooted("/work/acme. inc"), "Main"},
	}
	if runtime.GOOS == "windows" {
		rows = append(
			rows,
			row{"backslashes", `D:\work\**`, "Main"},
			row{"the home directory with a backslash", `~\code\work`, "Main"},
			row{"a share", `\\files.example\shared\**`, "Main"},
			row{"a share of any server", "//*/shared", "Main"},
			row{"a dot before a wildcard", "D:/work/acme.*", "Main"},
		)
	} else {
		rows = append(
			rows,
			row{"a dot at the end of a name", "/work/acme.", "Main"},
			row{"a blank at the end of a name", "/work/acme /api", "Main"},
			row{"characters Windows reserves", `/work/a:b|c"d<e>`, "Main"},
		)
	}
	for _, tt := range rows {
		t.Run(tt.name, func(t *testing.T) {
			cfg := mustLoad(t, withProjects(project(t, tt.path, tt.account)))

			want := []config.ProjectSetting{{Path: tt.path, Account: tt.account}}
			if !slices.Equal(cfg.Projects, want) {
				t.Errorf("projects = %+v, want %+v", cfg.Projects, want)
			}
		})
	}

	t.Run("a label in spaces", func(t *testing.T) {
		cfg := mustLoad(t, withProjects(project(t, "~/work", " \tMain ")))

		if got := cfg.Projects[0].Account; got != "Main" {
			t.Errorf("the account is %q, want it without the spaces", got)
		}
	})
	t.Run("two accounts that share a label no project names", func(t *testing.T) {
		mustLoad(t, `{"accounts":[{"configDir":"~/.claude","label":"Twin"},{"configDir":"~/.claude-b","label":"Twin"}]}`)
	})
}

// A path that can match no folder is refused: its project would open in the
// wrong account, and nothing would say so.
func TestLoad_ProjectsRefused(t *testing.T) {
	type row struct {
		name, path, account string
		want                string // what follows projects[1].
	}
	rows := []row{
		{"no path", "", "Main", "path must not be empty"},
		{"a blank path", " \t", "Main", "path must not be empty"},
		{"a . segment", rooted("/work/./api"), "Main", "path: the pattern has a . or .. segment"},
		{"a .. segment", rooted("/work/../api"), "Main", "path: the pattern has a . or .. segment"},
		{"a .. segment after the home directory", "~/../work", "Main", "path: the pattern has a . or .. segment"},
		{"** in a segment", rooted("/work/api**"), "Main", "path: the pattern has ** beside other characters in a segment"},
		{"a control character", rooted("/work/a\x1bb"), "Main", "path: the pattern holds a control character"},
		{"a duplicate", rooted("/first/**"), "Work", "path: the pattern matches the same folders as an earlier one"},
		{"a long path", rooted("/" + strings.Repeat("a", 1024)), "Main", "path: the pattern is longer than 1024 characters"},
		{"no account", rooted("/work"), "", "account must not be empty"},
		{"a blank account", rooted("/work"), " \t", "account must not be empty"},
		{
			"an unknown label", rooted("/work"), "Nope",
			`account "Nope" names no account; the accounts with labels are "Main", "Work", "Twin", "twin"`,
		},
		{
			"an ambiguous label", rooted("/work"), "Twin",
			`account "Twin" names more than one account: accounts[2] "Twin", accounts[3] "twin"`,
		},
	}
	relative := []string{"work/**", "./work", "../work", "**", "~", "~example/work", "~work", " " + rooted("/work")}
	if runtime.GOOS == "windows" {
		relative = append(relative, "/work/**", `\work`, "D:work", "D:")
		for _, refused := range []struct{ path, name, reason string }{
			{"D:/work/acme.", "acme.", "ends in a dot or a blank, which Windows drops"},
			{"D:/work/acme ", "acme ", "ends in a dot or a blank, which Windows drops"},
			{"D:/work/acme /api", "acme ", "ends in a dot or a blank, which Windows drops"},
			{`D:\work\acme.\api`, "acme.", "ends in a dot or a blank, which Windows drops"},
			{"D:/work/...", "...", "ends in a dot or a blank, which Windows drops"},
			{"D:/work/*.", "*.", "ends in a dot or a blank, which Windows drops"},
			{"~/work./api", "work.", "ends in a dot or a blank, which Windows drops"},
			{`\\files\shared\acme.`, "acme.", "ends in a dot or a blank, which Windows drops"},
			{"D:/work/<client>/**", "<client>", `holds "<", which Windows does not allow`},
			{"D:/work/client>", "client>", `holds ">", which Windows does not allow`},
			{"D:/work/a:b", "a:b", `holds ":", which Windows does not allow`},
			{"D:/work/a|b", "a|b", `holds "|", which Windows does not allow`},
			{`D:/work/"acme"`, `"acme"`, `holds "\"", which Windows does not allow`},
			{"~/D:/work", "D:", `holds ":", which Windows does not allow`},
		} {
			rows = append(rows, row{
				"a name Windows never has, in " + refused.path, refused.path, "Main",
				fmt.Sprintf("path %q matches no folder: the name %q %s", refused.path, refused.name, refused.reason),
			})
		}
		for path, reason := range map[string]string{
			`\\?\D:\work`:             `write it as "D:/work"`,
			"//?/D:/work/**":          `write it as "D:/work/**"`,
			`\??\D:\work`:             `write it as "D:/work"`,
			`\\?\UNC\files\shared\**`: `write it as "//files/shared/**"`,
			"//?/unc/files/shared":    `write it as "//files/shared"`,
			"///files/shared":         `write it as "//files/shared"`,
			`\\\\files\shared`:        `write it as "//files/shared"`,
			`\\.\D:\work`:             `write it as "D:/work"`,
			`//./UNC/files/shared`:    `write it as "//files/shared"`,
			`\\?\UNC\\files\shared`:   `write it as "//files/shared"`,
			`\\?\D:\work\acme.`:       `the name "acme." ends in a dot or a blank, which Windows drops`,
			`\\?\D:\work\..\acme`:     "the pattern has a . or .. segment",
			`\\?\D:`:                  "it must begin with a drive or a share, as D:/work and //files/shared do",
			`\\.\NUL`:                 "it must begin with a drive or a share, as D:/work and //files/shared do",
			`\\?\Volume{1a2b}\work`:   "it must begin with a drive or a share, as D:/work and //files/shared do",
			"/??/work/**":             "it must begin with a drive or a share, as D:/work and //files/shared do",
		} {
			rows = append(rows, row{
				"a beginning no working folder has, in " + path, path, "Main",
				fmt.Sprintf("path %q matches no folder: %s", path, reason),
			})
		}
	} else {
		relative = append(relative, "D:/work/**", `~\work`)
	}
	for _, path := range relative {
		rows = append(rows, row{"the relative path " + path, path, "Main", fmt.Sprintf("path %q must be an absolute path or start with ~/", path)})
	}
	for _, tt := range rows {
		t.Run(tt.name, func(t *testing.T) {
			path := writeConfig(t, withProjects(project(t, rooted("/first"), "Main"), project(t, tt.path, tt.account)))

			cfg, err := config.Load(path, home)

			if want := "invalid config " + path + ": projects[1]." + tt.want; err == nil || err.Error() != want {
				t.Errorf("Load: error\n%v\nwant\n%s", err, want)
			}
			if !reflect.DeepEqual(cfg, config.Config{}) {
				t.Errorf("Load gave %+v with its error", cfg)
			}
		})
	}

	for name, unknown := range map[string]string{"no home directory": "", "a relative home directory": "example"} {
		t.Run(name, func(t *testing.T) {
			contents := `{"accounts":[{"configDir":` + q(t, abs(".claude")) + `,"label":"Main"}],"projects":[` + project(t, "~/work", "Main") + `]}`

			_, err := config.Load(writeConfig(t, contents), unknown)

			want := `projects[0].path "~/work" starts from the home directory, whose absolute path is not known`
			if err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("Load: error\n%v\nwant one that ends in\n%s", err, want)
			}
		})
	}
}

// Whoever writes a path as its error says has one that is taken.
func TestLoad_AdviceOnAPathIsTaken(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only an error about a Windows path says how to write it")
	}
	advised := 0
	for _, prefix := range []string{
		`\\?\`, `\\.\`, `\??\`, `//?/`, `//./`, `/??/`, `\\?\UNC\`, `//./unc/`, `\\?\UNC\\`, `\\\`, `////`, `\\?\UNC\?\`, `\\.\\\?\`,
	} {
		for _, rest := range []string{
			``, `D:`, `D:\`, `D:\work`, `D:/work/**`, `D:\work\acme.`, `D:\work \api`, `D:\work\..\acme`, `D:\work\.`, `D:\work**`, `D:\a|b`,
			`files`, `files\shared`, `files\shared\**`, `files\shared\acme.`, `files\..\shared`, `UNC\files\shared`, `Volume{1a2b}\work`,
		} {
			path := prefix + rest
			_, err := config.Load(writeConfig(t, withProjects(project(t, path, "Main"))), home)
			if err == nil {
				continue
			}
			_, quoted, found := strings.Cut(err.Error(), "write it as ")
			if !found {
				continue
			}
			advised++
			advice, unquoteErr := strconv.Unquote(quoted)
			if unquoteErr != nil {
				t.Fatalf("%s: the advice %s is no quoted path: %v", path, quoted, unquoteErr)
			}
			if _, err := config.Load(writeConfig(t, withProjects(project(t, advice, "Main"))), home); err != nil {
				t.Errorf("%s: the advice %q is refused: %v", path, advice, err)
			}
		}
	}
	if advised < 50 {
		t.Errorf("only %d of the paths had advice", advised)
	}
}

// A letter that is not saved as UTF-8 reads as U+FFFD. The path would match no
// folder of its real name, and nothing would say so.
func TestLoad_ProjectPathNotSavedAsUTF8(t *testing.T) {
	for name, folder := range map[string]string{
		"Windows-1252": "B\xfcro",
		"cut off":      "B\xc3",
		"U+FFFD":       "B\ufffdro",
	} {
		t.Run(name, func(t *testing.T) {
			contents := `{` + fiveAccounts + `,"projects":[{"path":"~/work/**","account":"Main"},{"path":"~/work/` + folder + `/**","account":"Work"}]}`
			read := strings.ToValidUTF8("~/work/"+folder+"/**", "\ufffd")
			want := fmt.Sprintf(`projects[1].path %q holds U+FFFD, which stands for a character that could not be read: `+
				`the file is probably not saved as UTF-8; save it as UTF-8 and write the path again`, read)
			assertRefused(t, contents, want)

			path := writeConfig(t, contents)
			if _, err := config.Load(path, home); err == nil || err.Error() != "invalid config "+path+": "+want {
				t.Errorf("Load: error\n%v\nwant one that ends in\n%s", err, want)
			}
		})
	}

	t.Run("in the other names", func(t *testing.T) {
		cfg := mustLoad(t, `{"accounts":[{"configDir":"~/.claude-B`+"\xfc"+`ro","label":"B`+"\xfc"+`ro","plan":"B`+"\xfc"+`ro"}]}`)
		if got := cfg.Accounts[0].Label; got != "B\ufffdro" {
			t.Errorf("the label is %q, want it taken as in 0.1", got)
		}
	})
}

func TestConfig_ProjectMapResolves(t *testing.T) {
	cfg := mustLoad(t, withProjects(
		project(t, "~/code/**", "main"),
		project(t, "~/code/work/**", " Work"),
		project(t, rooted("/srv/acme"), "Work"),
	))
	mainAccount, work := cfg.Accounts[0].Dir(home), cfg.Accounts[1].Dir(home)
	inCode := projectmap.Match{Path: "~/code/**", Account: mainAccount}
	inWork := projectmap.Match{Path: "~/code/work/**", Account: work}
	inAcme := projectmap.Match{Path: rooted("/srv/acme"), Account: work}

	// The home directory is put in front of the pattern as text, however it
	// is spelled.
	for _, spelled := range []string{home, home + string(filepath.Separator), filepath.Join(home, "x") + "/../", filepath.Dir(home) + "/./" + filepath.Base(home)} {
		projects, err := cfg.ProjectMap(spelled)
		if err != nil {
			t.Fatalf("ProjectMap(%q): %v", spelled, err)
		}
		for dir, want := range map[string]projectmap.Match{
			filepath.Join(home, "code"):                inCode,
			filepath.Join(home, "code", "tool", "src"): inCode,
			filepath.Join(home, "code", "work", "api"): inWork,
			filepath.FromSlash(rooted("/srv/acme/x")):  inAcme,
			filepath.Join(home, "notes"):               {},
			filepath.FromSlash(rooted("/srv")):         {},
		} {
			got, found := projects.Resolve(dir)
			if got != want || found != (want != projectmap.Match{}) {
				t.Errorf("with the home directory %q, Resolve(%q) = %+v, %t, want %+v", spelled, dir, got, found, want)
			}
		}
		if got, want := projects.Patterns(work), []string{inWork.Path, inAcme.Path}; !slices.Equal(got, want) {
			t.Errorf("Patterns of the account Work = %q, want %q", got, want)
		}
	}
}

func TestConfig_ProjectMapOfNoProjects(t *testing.T) {
	projects, err := config.Defaults().ProjectMap("")
	if err != nil {
		t.Fatalf("ProjectMap: %v", err)
	}
	if match, found := projects.Resolve(rooted("/work")); found {
		t.Errorf("Resolve = %+v, want no match", match)
	}
}

func TestAccountByLabel(t *testing.T) {
	cfg := mustLoad(t, `{`+fiveAccounts+`}`)
	unlabelled := config.Defaults()
	unlabelled.Accounts = []config.AccountSetting{{ConfigDir: "~/.claude"}}

	for _, tt := range []struct {
		name  string
		cfg   config.Config
		label string
		want  string // the account's configDir, or "" for an error
		err   error
		text  string
	}{
		{name: "as written", cfg: cfg, label: "Work", want: "~/.claude-work"},
		{name: "in another case", cfg: cfg, label: "MAIN", want: "~/.claude"},
		{name: "in spaces", cfg: cfg, label: " \tWork\n", want: "~/.claude-work"},
		{
			name: "unknown", cfg: cfg, label: " Wor ", err: config.ErrNoSuchAccount,
			text: `"Wor" names no account; the accounts with labels are "Main", "Work", "Twin", "twin"`,
		},
		{
			name: "empty, beside an account without a label", cfg: cfg, label: "", err: config.ErrNoSuchAccount,
			text: `"" names no account; the accounts with labels are "Main", "Work", "Twin", "twin"`,
		},
		{
			name: "none has a label", cfg: unlabelled, label: "Main", err: config.ErrNoSuchAccount,
			text: `"Main" names no account; the accounts with labels are none`,
		},
		{
			name: "of two accounts, one letter for letter", cfg: cfg, label: "Twin", err: config.ErrAmbiguousLabel,
			text: `"Twin" names more than one account: accounts[2] "Twin", accounts[3] "twin"`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.cfg.AccountByLabel(tt.label)

			if got.ConfigDir != tt.want || !errors.Is(err, tt.err) || (err != nil && err.Error() != tt.text) {
				t.Errorf("AccountByLabel(%q) = %+v, %v; want configDir %q and the error %q", tt.label, got, err, tt.want, tt.text)
			}
		})
	}
}

func TestConfig_NameDefault(t *testing.T) {
	accounts := func(accounts ...config.AccountSetting) config.Config {
		cfg := config.Defaults()
		cfg.Accounts = accounts
		return cfg
	}
	add := func(label string) string {
		return `; to name the default account, add {"configDir": "~/.claude", "label": "` + label + `"} to accounts`
	}
	for _, tt := range []struct {
		name string
		cfg  config.Config
		want string
	}{
		{"no accounts", accounts(), add("Main")},
		{"only others", accounts(config.AccountSetting{ConfigDir: "~/.claude-work", Label: "Work"}), add("Main")},
		{"another has the usual label", accounts(config.AccountSetting{ConfigDir: "~/.claude-work", Label: "MAIN"}), add("Main 2")},
		{
			"two others share the usual label and one has the next",
			accounts(
				config.AccountSetting{ConfigDir: "~/.claude-b", Label: "Main"}, config.AccountSetting{ConfigDir: "~/.claude-c", Label: "main"},
				config.AccountSetting{ConfigDir: "~/.claude-d", Label: "main 2"},
			),
			add("Main 3"),
		},
		{
			"it is listed without a label",
			accounts(config.AccountSetting{ConfigDir: "~/.claude-work", Label: "Work"}, config.AccountSetting{ConfigDir: "~/.claude/", Label: "\u200d"}),
			"; to name the default account, give accounts[1] a label",
		},
		{"it has one", accounts(config.AccountSetting{ConfigDir: "~/.claude", Label: "Home"}), ""},
	} {
		if got := tt.cfg.NameDefault(home); got != tt.want {
			t.Errorf("%s: NameDefault = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// Two labels that differ only in a zero-width joiner look alike, so neither
// is chosen over the other. The error shows a label as it is.
func TestAccountByLabel_PassesOverJoiners(t *testing.T) {
	cfg := config.Defaults()
	cfg.Accounts = []config.AccountSetting{
		{ConfigDir: "~/.claude", Label: "Main"},
		{ConfigDir: "~/.claude-b", Label: "ma\u200din"},
		{ConfigDir: "~/.claude-c", Label: familyEmoji},
		{ConfigDir: "~/.claude-d", Label: persianWord},
		{ConfigDir: "~/.claude-e", Label: "\u200d"},
	}
	for name, label := range map[string]string{
		"the label without": "Main", "the label with": "ma\u200din", "another place": "MAI\u200cN", "one beside a space": "Main \u200d",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := cfg.AccountByLabel(label)

			if got.ConfigDir != "" || !errors.Is(err, config.ErrAmbiguousLabel) ||
				!strings.HasSuffix(err.Error(), `names more than one account: accounts[0] "Main", accounts[1] "ma`+"\u200d"+`in"`) {
				t.Errorf("AccountByLabel(%q) = %+v, %v; want both accounts named", label, got, err)
			}
		})
	}
	for name, tt := range map[string]struct{ label, want string }{
		"a family emoji":                    {familyEmoji, "~/.claude-c"},
		"a family emoji taken apart":        {strings.ReplaceAll(familyEmoji, "\u200d", ""), "~/.claude-c"},
		"a Persian word":                    {persianWord, "~/.claude-d"},
		"a Persian word without its joiner": {strings.ReplaceAll(persianWord, "\u200c", ""), "~/.claude-d"},
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := cfg.AccountByLabel(tt.label); err != nil || got.ConfigDir != tt.want {
				t.Errorf("AccountByLabel(%q) = %+v, %v; want the account %s", tt.label, got, err, tt.want)
			}
		})
	}
	// A label with nothing but joiners shows as none, and is none here.
	for _, label := range []string{"", "\u200d", "\u200c"} {
		if got, err := cfg.AccountByLabel(label); !errors.Is(err, config.ErrNoSuchAccount) {
			t.Errorf("AccountByLabel(%q) = %+v, %v; want no such account", label, got, err)
		}
	}
	_, err := cfg.AccountByLabel(`a"\u200d` + "\u202e\u200d")
	want := `"a\"\\u200d\u202e` + "\u200d" + `" names no account; the accounts with labels are "Main", "ma` + "\u200d" + `in", "` +
		familyEmoji + `", "` + persianWord + `"`
	if err == nil || err.Error() != want {
		t.Errorf("AccountByLabel of an unknown label: error\n%+q\nwant\n%+q", err, want)
	}
}

func TestLoad_ProjectOfALabelThatAnotherLooksLike(t *testing.T) {
	accounts := `"accounts":[{"configDir":"~/.claude","label":"Main"},{"configDir":"~/.claude-b","label":"Ma\u200din"}]`
	mustLoad(t, `{`+accounts+`}`)

	_, err := config.Load(writeConfig(t, `{`+accounts+`,"projects":[`+project(t, "~/work", "Main")+`]}`), home)

	if want := `projects[0].account "Main" names more than one account`; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Load: error %v, want one containing %q", err, want)
	}
}

func TestAccountSetting_Folder(t *testing.T) {
	rows := map[string]string{
		"~/.claude-b":            filepath.Join(home, ".claude-b"),
		`~\.Claude-B`:            filepath.Join(home, ".Claude-B"),
		"~/x/../.claude-b/":      filepath.Join(home, ".claude-b"),
		abs(".Claude-Work"):      filepath.Join(home, ".Claude-Work"),
		abs("x/./../.claude-b/"): filepath.Join(home, ".claude-b"),
	}
	if runtime.GOOS == "windows" {
		rows["C:/Users/Example/.claude-b"] = `C:\Users\Example\.claude-b`
		rows["C:/Users/Example/.claude-b."] = `C:\Users\Example\.claude-b`
	}
	for configDir, want := range rows {
		account := config.AccountSetting{ConfigDir: configDir}

		got := account.Folder(home)

		if got != want {
			t.Errorf("Folder of %q = %q, want %q", configDir, got, want)
		}
		if key := config.ResolveConfigDir(got, home); key != account.Dir(home) {
			t.Errorf("Folder of %q has the key %q, want the account's, %q", configDir, key, account.Dir(home))
		}
	}
}

// Folder and Dir name one folder, whatever stands at the end of configDir:
// Windows drops the dots and blanks there, a few at a time.
func TestAccountSetting_FolderHasTheKeyOfDir(t *testing.T) {
	endings := []string{""}
	for next := endings; len(next[0]) < 5; {
		var longer []string
		for _, ending := range next {
			for _, last := range []string{" ", ".", "/", `\`} {
				longer = append(longer, ending+last)
			}
		}
		endings, next = append(endings, longer...), longer
	}
	for _, dir := range []string{"~/.claude-b", abs(".Claude-Work"), rooted("/a"), "~/a..", rooted("/NUL"), `~\x`} {
		for _, ending := range endings {
			account := config.AccountSetting{ConfigDir: dir + ending}

			folder := account.Folder(home)

			if key := config.ResolveConfigDir(folder, home); key != account.Dir(home) {
				t.Errorf("Folder of %q = %q, whose key is %q, want the account's, %q", account.ConfigDir, folder, key, account.Dir(home))
			}
		}
	}
}

// loadMap loads the account map of a config file with contents, and returns
// the file's path too.
func loadMap(t *testing.T, contents string) (path string, cfg config.Config, warning, err error) {
	t.Helper()
	path = writeConfig(t, contents)
	cfg, warning, err = config.LoadAccountMap(path, home)
	return path, cfg, warning, err
}

// theMap returns the defaults with the two accounts and the project that
// mapKeys assigns.
func theMap(claudePath string) config.Config {
	cfg := config.Defaults()
	cfg.ClaudePath = claudePath
	cfg.Accounts = []config.AccountSetting{{ConfigDir: "~/.claude", Label: "Main", Purpose: "Own projects"}, {ConfigDir: "~/.claude-work", Label: "Work"}}
	cfg.Projects = []config.ProjectSetting{{Path: "~/work/**", Account: "Work"}}
	return cfg
}

const mapKeys = `"accounts":[{"configDir":"~/.claude","label":" Main ","purpose":" Own projects "},{"configDir":"~/.claude-work","label":"Work"}],` +
	`"projects":[{"path":"~/work/**","account":" Work "}]`

func TestLoadAccountMap_TakesOnlyTheMap(t *testing.T) {
	_, cfg, warning, err := loadMap(t, "\xef\xbb\xbf"+`{"port":9000,"retentionDays":7,"claudePath":"/opt/example/claude",`+mapKeys+`}`)

	if warning != nil || err != nil {
		t.Fatalf("LoadAccountMap: warning %v, error %v; want neither", warning, err)
	}
	if want := theMap("/opt/example/claude"); !reflect.DeepEqual(cfg, want) {
		t.Errorf("LoadAccountMap = %+v, want the defaults with the map, %+v", cfg, want)
	}
}

func TestLoadAccountMap_WarnsOnOtherErrors(t *testing.T) {
	for name, tt := range map[string]struct{ keys, claudePath, want string }{
		"a value out of range":         {`"retentionDays":0,"claudePath":"/opt/example/claude"`, "/opt/example/claude", "retentionDays 0 is below 1"},
		"an unknown key":               {`"color":"blue","claudePath":"/opt/example/claude"`, "/opt/example/claude", `unknown field "color"`},
		"a value of another type":      {`"port":"9000"`, "", "port"},
		"a claudePath of another type": {`"claudePath":["claude"]`, "", "claudePath"},
	} {
		t.Run(name, func(t *testing.T) {
			path, cfg, warning, err := loadMap(t, `{`+tt.keys+`,`+mapKeys+`}`)
			if err != nil {
				t.Fatalf("LoadAccountMap: %v", err)
			}

			_, loadErr := config.Load(path, home)
			if loadErr == nil || warning == nil || warning.Error() != loadErr.Error() || !strings.Contains(warning.Error(), tt.want) {
				t.Errorf("warning\n%v\nwant Load's error, which holds %q:\n%v", warning, tt.want, loadErr)
			}
			if want := theMap(tt.claudePath); !reflect.DeepEqual(cfg, want) {
				t.Errorf("LoadAccountMap = %+v, want the defaults with the map, %+v", cfg, want)
			}
		})
	}
}

// assertRefused fails the test unless the account map of a config file with
// contents is refused, with an error that names the file and holds want.
func assertRefused(t *testing.T, contents, want string) {
	t.Helper()
	path, cfg, warning, err := loadMap(t, contents)
	if err == nil {
		t.Fatalf("LoadAccountMap gave %+v, want an error that holds %q", cfg, want)
	}
	// The file's path holds the name of the test, so it is cut off first.
	if says, named := strings.CutPrefix(err.Error(), "invalid config "+path+": "); !named || !strings.Contains(says, want) {
		t.Errorf("LoadAccountMap: error\n%v\nwant one that names %s first and then holds\n%s", err, path, want)
	}
	if warning != nil || !reflect.DeepEqual(cfg, config.Config{}) {
		t.Errorf("LoadAccountMap gave %+v and the warning %v with its error", cfg, warning)
	}
}

func TestLoadAccountMap_RefusesABrokenMap(t *testing.T) {
	const account = `"accounts":[{"configDir":"~/.claude","label":"Main"}]`
	for name, tt := range map[string]struct{ contents, want string }{
		"an unknown label":                 {`{` + account + `,"projects":[{"path":"~/work","account":"Nope"}]}`, `projects[0].account "Nope" names no account`},
		"a bad pattern":                    {`{` + account + `,"projects":[{"path":"~/work**","account":"Main"}]}`, "projects[0].path: "},
		"a relative pattern":               {`{` + account + `,"projects":[{"path":"work","account":"Main"}]}`, `projects[0].path "work" must be`},
		"a broken map beside other errors": {`{"port":80,"color":1,` + account + `,"projects":[{"path":"work","account":"Main"}]}`, `projects[0].path "work" must be`},
		"accounts as a string":             {`{"accounts":"Main"}`, "accounts: must be an array, not a string"},
		"projects as an object":            {`{"projects":{"~/work":"Main"}}`, "projects: must be an array, not an object"},
		"an unknown key in an account":     {`{"accounts":[{"configDir":"~/.claude","lable":"Main"}]}`, `accounts[0]: json: unknown field "lable"`},
		"an unknown key in a project":      {`{` + account + `,"projects":[{"path":"~/work","acount":"Main"}]}`, `projects[0]: json: unknown field "acount"`},
		"an account out of range":          {`{"accounts":[{"configDir":"~/.claude","dailyBudgetUSD":-1}]}`, "accounts[0].dailyBudgetUSD -1 is below 0"},
		"two accounts for one folder":      {`{"accounts":[{"configDir":"~/.claude"},{"configDir":"~/.claude/"}]}`, "accounts[1].configDir duplicates accounts[0]"},
	} {
		t.Run(name, func(t *testing.T) {
			assertRefused(t, tt.contents, tt.want)
		})
	}
}

func TestLoadAccountMap_RefusesInvalidJSON(t *testing.T) {
	for name, contents := range map[string]string{
		"not JSON":              `port = 8289`,
		"an empty file":         ``,
		"an array":              `[]`,
		"cut off after the map": `{` + mapKeys,
		"a second object":       `{` + mapKeys + `} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			assertRefused(t, contents, "")
		})
	}
}

func TestLoadAccountMap_MissingFileIsEmpty(t *testing.T) {
	cfg, warning, err := config.LoadAccountMap(filepath.Join(t.TempDir(), "absent", "config.json"), home)

	if want := config.Defaults(); warning != nil || err != nil || !reflect.DeepEqual(cfg, want) {
		t.Errorf("LoadAccountMap of a missing file = %+v, warning %v, error %v; want the defaults alone", cfg, warning, err)
	}
}

func TestLoadAccountMap_UnreadableFileIsAnError(t *testing.T) {
	path := t.TempDir()

	cfg, warning, err := config.LoadAccountMap(path, home)

	if err == nil || !strings.Contains(err.Error(), path) || warning != nil || !reflect.DeepEqual(cfg, config.Config{}) {
		t.Errorf("LoadAccountMap of a directory = %+v, warning %v, error %v; want an error that names it", cfg, warning, err)
	}
}

// Load and LoadAccountMap name the key of a value they cannot take, and say
// what it has to be in the words of JSON.
func TestLoad_NamesTheKeyOfAValueOfTheWrongType(t *testing.T) {
	const account = `"accounts":[{"configDir":"~/.claude","label":"Main"},`
	for _, tt := range []struct{ contents, want string }{
		{`[]`, "must be an object, not an array"},
		{`"Main"`, "must be an object, not a string"},
		{`{"accounts":"Main"}`, "accounts: must be an array, not a string"},
		{`{"accounts":["Main"]}`, "accounts[0]: must be an object, not a string"},
		{`{` + account + `{"configDir":"~/.claude-b","label":5}]}`, "accounts[1].label: must be a string, not a number"},
		{`{` + account + `{"configDir":"~/.claude-b","purpose":true}]}`, "accounts[1].purpose: must be a string, not true or false"},
		{`{` + account + `{"configDir":"~/.claude-b","dailyBudgetUSD":"5"}]}`, "accounts[1].dailyBudgetUSD: must be a number, not a string"},
		{`{` + account + `{"configDir":"~/.claude-b","dailyBudgetUSD":1e999}]}`, "accounts[1].dailyBudgetUSD: 1e999 is not a number, or is too large"},
		{`{` + account + `{"configDir":"~/.claude-b","credits":{"usd":5}}]}`, "accounts[1].credits: must be an array, not an object"},
		{`{` + account + `{"configDir":"~/.claude-b","credits":[5]}]}`, "accounts[1].credits[0]: must be an object, not a number"},
		{`{` + account + `{"configDir":"~/.claude-b","credits":[null,{"usd":"5"}]}]}`, "accounts[1].credits[1].usd: must be a number, not a string"},
		{`{` + account + `{"configDir":"~/.claude-b","credits":[{"used":5}]}]}`, `accounts[1].credits[0]: json: unknown field "used"`},
		{`{` + account + `{"configDir":"~/.claude-b","lable":"B"}]}`, `accounts[1]: json: unknown field "lable"`},
		{`{"projects":{"~/work":"Main"}}`, "projects: must be an array, not an object"},
		{`{"projects":[{"path":"~/work","account":["Main"]}]}`, "projects[0].account: must be a string, not an array"},
		{`{"projects":[{"path":"~/work","account":"Main"},{"path":{}}]}`, "projects[1].path: must be a string, not an object"},
		{`{"projects":[{"path":"~/work","acount":"Main"}]}`, `projects[0]: json: unknown field "acount"`},
	} {
		path, _, warning, err := loadMap(t, tt.contents)
		want := "invalid config " + path + ": " + tt.want
		if warning != nil || err == nil || err.Error() != want {
			t.Errorf("LoadAccountMap: warning %v, error\n%v\nwant no warning and\n%s", warning, err, want)
		}
		if _, err := config.Load(path, home); err == nil || err.Error() != want {
			t.Errorf("Load: error\n%v\nwant\n%s", err, want)
		}
	}

	for _, tt := range []struct{ contents, want string }{
		{`{"port":"9000"}`, "port: must be a whole number, not a string"},
		{`{"port":9000.5}`, "port: 9000.5 is not a whole number, or is too large"},
		{`{"appWindow":"no"}`, "appWindow: must be true or false, not a string"},
		{`{"alerts":[]}`, "alerts: must be an object, not an array"},
		{`{"alerts":{"weeklyPct":"90"}}`, "alerts.weeklyPct: must be a number, not a string"},
		{`{"claudePath":["claude"]}`, "claudePath: must be a string, not an array"},
	} {
		path, _, warning, err := loadMap(t, tt.contents)
		want := "invalid config " + path + ": " + tt.want
		if err != nil || warning == nil || warning.Error() != want {
			t.Errorf("LoadAccountMap: error %v, warning\n%v\nwant no error and\n%s", err, warning, want)
		}
	}
}

// Of a list that is there twice, the last one counts, and nothing of the first
// is left in it: not a value its entry leaves out, nor an entry it does not
// have.
func TestLoad_TheLastOfTwoListsReplacesTheFirst(t *testing.T) {
	accounts := []string{
		`[{"configDir":"~/.claude","label":"Main","purpose":"Clients","plan":"Ultra","dailyBudgetUSD":5,"credits":[{"usd":5,"addedAt":"2026-11-21T12:00:00Z"}]},` +
			`{"configDir":"~/.claude-b","label":"B"}]`,
		`[{"configDir":"~/.claude-b"},{"configDir":"~/.claude"}]`,
		`[{"configDir":"~/.claude-b","label":"Main"}]`,
		`[{"label":"Main"}]`, `[{}]`, `[null]`, `[]`, `null`,
	}
	projects := []string{
		`[{"path":"~/play","account":"Main"},{"path":"~/work","account":"B"}]`,
		`[{"path":"~/work"}]`, `[{"account":"Main"}]`, `[{"path":"~/code","account":"Main"}]`, `[{}]`, `[null]`, `[]`, `null`,
	}
	credits := []string{
		`[{"usd":5,"addedAt":"2026-11-21T12:00:00Z"},{"usd":6,"addedAt":"2026-11-22T12:00:00Z"}]`,
		`[{"usd":7}]`, `[{"addedAt":"2026-11-23T12:00:00Z"}]`, `[{"usd":8,"addedAt":"2026-11-24T12:00:00Z"}]`, `[{}]`, `[null]`, `[]`, `null`,
	}
	type read struct {
		cfg, mapped          config.Config
		err, warning, mapErr string
	}
	// load reads a config with both functions, without its path in the errors.
	load := func(t *testing.T, contents string) (got read) {
		t.Helper()
		path := writeConfig(t, contents)
		text := func(err error) string { return strings.ReplaceAll(fmt.Sprint(err), path, "config.json") }
		cfg, err := config.Load(path, home)
		mapped, warning, mapErr := config.LoadAccountMap(path, home)
		return read{cfg: cfg, err: text(err), mapped: mapped, warning: text(warning), mapErr: text(mapErr)}
	}
	for key, lists := range map[string]struct {
		once, twice string
		of          []string
	}{
		"accounts": {`{%s"accounts":%s,"projects":[{"path":"~/x","account":"Main"}]}`, `"Accounts":%s,`, accounts},
		"projects": {`{` + fiveAccounts + `,%s"projects":%s}`, `"projects":%s,`, append(projects, `[{"path":"~/x","account":"Work"}]`)},
		"credits":  {`{"accounts":[{"configDir":"~/.claude",%s"credits":%s}]}`, `"credits":%s,`, credits},
	} {
		t.Run(key, func(t *testing.T) {
			for _, first := range lists.of {
				for _, last := range lists.of {
					once, twice := fmt.Sprintf(lists.once, "", last), fmt.Sprintf(lists.once, fmt.Sprintf(lists.twice, first), last)

					if got, want := load(t, twice), load(t, once); !reflect.DeepEqual(got, want) {
						t.Errorf("%s\nreads as    %+v\nwant it as  %+v\nwhich is how the last list reads alone", twice, got, want)
					}
				}
			}
		})
	}
}

// A key that no list has is refused in the first of two lists as well.
func TestLoad_UnknownKeyInAListThatIsReplaced(t *testing.T) {
	for _, tt := range []struct{ contents, want string }{
		{`{"accounts":[{"lable":"Main"}],"accounts":[]}`, `accounts[0]: json: unknown field "lable"`},
		{`{"projects":[{"acount":"Main"}],"projects":[]}`, `projects[0]: json: unknown field "acount"`},
		{`{"accounts":[{"configDir":"~/.claude","credits":[{"used":5}],"credits":[]}]}`, `accounts[0].credits[0]: json: unknown field "used"`},
		{`{"accounts":[{"configDir":"~/.claude","credits":[{"used":5}]}],"accounts":[],"port":9000}`, `accounts[0].credits[0]: json: unknown field "used"`},
	} {
		assertRefused(t, tt.contents, tt.want)
		path := writeConfig(t, tt.contents)
		if _, err := config.Load(path, home); err == nil || err.Error() != "invalid config "+path+": "+tt.want {
			t.Errorf("Load: error\n%v\nwant one that ends in\n%s", err, tt.want)
		}
	}
}

// LoadAccountMap reads claudePath as Load does, also when it is there twice.
func TestLoadAccountMap_ClaudePathWrittenTwice(t *testing.T) {
	for contents, want := range map[string]string{
		`{"claudePath":"/opt/example/claude","claudePath":null}`:                "/opt/example/claude",
		`{"claudePath":null,"claudePath":"/opt/example/claude"}`:                "/opt/example/claude",
		`{"claudePath":"/opt/other/claude","claudePath":"/opt/example/claude"}`: "/opt/example/claude",
		`{"claudePath":"/opt/example/claude","claudePath":""}`:                  "",
		`{"claudePath":null}`: "",
	} {
		loaded := mustLoad(t, contents)

		_, cfg, warning, err := loadMap(t, contents)

		if warning != nil || err != nil || cfg.ClaudePath != want || loaded.ClaudePath != want {
			t.Errorf("%s: LoadAccountMap reads %q, warning %v, error %v; Load reads %q; want %q from both",
				contents, cfg.ClaudePath, warning, err, loaded.ClaudePath, want)
		}
	}
}
