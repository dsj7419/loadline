// Package config locates Loadline's files on each platform and reads its
// configuration file. The ingest token's own file, whose path it names, is
// read and created by package token.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dsj7419/loadline/internal/domain"
)

// OpenMode says when the server opens the dashboard as it starts.
type OpenMode string

const (
	// OpenOncePerLogin opens the dashboard on the first start of a login
	// session and leaves later starts alone.
	OpenOncePerLogin OpenMode = "once_per_login"
	// OpenAlways opens the dashboard on every start.
	OpenAlways OpenMode = "always"
	// OpenNever never opens the dashboard.
	OpenNever OpenMode = "never"
)

var openModes = []OpenMode{OpenOncePerLogin, OpenAlways, OpenNever}

// ProfileMode says which browser profile a Chromium app window opens the
// dashboard in.
type ProfileMode string

const (
	// ProfileDedicated opens it in a profile of the dashboard's own, in the
	// data directory, which keeps out the browser's default apps and every
	// extension but one an organization installs by policy, and shares
	// nothing with the user's browsing.
	ProfileDedicated ProfileMode = "dedicated"
	// ProfileDefault opens it in the browser's default profile, beside the
	// user's own browsing.
	ProfileDefault ProfileMode = "default"
)

var profileModes = []ProfileMode{ProfileDedicated, ProfileDefault}

const (
	minPort = 1024
	maxPort = 65535
	// maxPlanLength is the most characters an account's plan may have: it
	// is shown in a badge.
	maxPlanLength = 32
	// maxLabelLength is the most characters an account's label may have: it
	// is the title of the account's card.
	maxLabelLength = 32
	// maxPurposeLength is the most characters an account's purpose may have:
	// it is one line on the account's card.
	maxPurposeLength = 40
)

// Config is the user-editable configuration. Every field has a default, so a
// config file only needs the keys it changes.
type Config struct {
	// Port is the loopback port the dashboard and ingest endpoint listen on.
	Port int `json:"port"`
	// OpenOnStart says when the dashboard opens as the server starts.
	OpenOnStart OpenMode `json:"openOnStart"`
	// Browser is "auto" for the system default, a well-known browser name, or
	// the path of a browser executable or of a batch file that starts one.
	Browser string `json:"browser"`
	// AppWindow opens the dashboard in a Chromium app window, without tabs or
	// an address bar.
	AppWindow bool `json:"appWindow"`
	// BrowserProfile says which profile a Chromium app window opens the
	// dashboard in.
	BrowserProfile ProfileMode `json:"browserProfile"`
	// IdleExitMinutes is how long the server waits with no live session
	// before it exits. Zero means never.
	IdleExitMinutes int `json:"idleExitMinutes"`
	// RetentionDays is how long recorded history is kept.
	RetentionDays int `json:"retentionDays"`
	// ClaudePath is the claude executable to run: an absolute path, or a name
	// to look up on PATH. Empty means claude. Any other path loads, and is
	// refused when claude is to run.
	ClaudePath string           `json:"claudePath"`
	Alerts     AlertSettings    `json:"alerts"`
	Accounts   []AccountSetting `json:"accounts"`
	// Projects says which account each project folder belongs to.
	Projects []ProjectSetting `json:"projects"`
}

// AlertSettings holds the thresholds that raise an alert.
type AlertSettings struct {
	// WeeklyPct is the weekly rate-limit usage, in percent, that alerts.
	WeeklyPct float64 `json:"weeklyPct"`
	// ContextPct is the context-window usage, in percent, that alerts.
	ContextPct float64 `json:"contextPct"`
	// NeedsYouSeconds is how long a session may wait for the user before it
	// alerts.
	NeedsYouSeconds int `json:"needsYouSeconds"`
}

// AccountSetting describes one Claude Code account by its config directory.
type AccountSetting struct {
	ConfigDir string `json:"configDir"`
	// Label is the name shown for the account. Empty means derive one.
	Label string `json:"label"`
	// Purpose says in a few words what the account is for. Empty means none
	// is given.
	Purpose string `json:"purpose"`
	// Plan is the plan name shown for the account in place of the one Claude
	// Code reports, which may be a legacy tier name. Empty means show the
	// reported one. It changes nothing but what is shown.
	Plan string `json:"plan"`
	// DailyBudgetUSD is the daily spend that is considered a full budget for
	// an API account. Zero means no budget.
	DailyBudgetUSD float64 `json:"dailyBudgetUSD"`
	// Credits are the usage credits added to a subscription account, which
	// it spends once it reaches a plan limit.
	Credits []CreditGrant `json:"credits"`
}

// CreditGrant is one purchase of usage credits: how many US dollars, and
// when they were added, as an RFC 3339 time with its offset.
type CreditGrant struct {
	USD     float64   `json:"usd"`
	AddedAt time.Time `json:"addedAt"`
}

// Defaults returns the configuration used when no file overrides it, apart
// from the port: main fixes the default port and passes it down in a Platform.
func Defaults() Config {
	return Config{
		OpenOnStart:     OpenOncePerLogin,
		Browser:         "auto",
		AppWindow:       true,
		BrowserProfile:  ProfileDedicated,
		IdleExitMinutes: 30,
		RetentionDays:   30,
		Alerts: AlertSettings{
			WeeklyPct:       90,
			ContextPct:      85,
			NeedsYouSeconds: 20,
		},
	}
}

// Load reads the config file at path. A missing file gives Defaults, but a
// link on the way to it that leads nowhere, or a missing drive, is an error.
// Keys the file sets override the defaults and every other key keeps its
// default value. Of a list that is there twice, the last one counts. A file
// with unknown keys or invalid values is an error, and so is one whose projects
// make no map (see ProjectMap). A file that names no port leaves it 0, and a
// missing file does too: Platform.Load fills in the platform's. home is the
// user's home directory, which an account's configDir (see AccountSetting.Dir)
// and a project's path may start from.
func Load(path, home string) (Config, error) {
	cfg, _, err := load(path, home)
	return cfg, err
}

// load is Load. Beside an error it gives the port that the file names all the
// same, or 0 (see namedPort).
func load(path, home string) (cfg Config, port int, err error) {
	data, found, err := readConfig(path)
	if err != nil {
		return Config{}, 0, err
	}
	if !found {
		return Defaults(), 0, nil
	}
	cfg, err = parse(data, home)
	if err != nil {
		return Config{}, namedPort(data), invalidConfig(path, err)
	}
	return cfg, 0, nil
}

// readConfig returns the contents of the config file at path, and whether
// there is such a file.
func readConfig(path string) (data []byte, found bool, err error) {
	data, err = os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		err = CheckAbsent(path)
		if err == nil {
			return nil, false, nil
		}
	}
	if err != nil {
		return nil, false, fmt.Errorf("read config %s: %w", path, err)
	}
	return data, true, nil
}

// CheckAbsent returns an error when the file at path, where the system finds
// nothing, may well be there: behind a link whose target is gone, or on a drive
// that is. Going on without config.json could start Claude Code in the wrong
// account, and without the settings that accounts share it would have none of
// their deny rules. The errors do not match fs.ErrNotExist, as they stand for
// no missing file. The server's checkDir goes up too, but follows the link: an
// account's folder that was deleted behind one is gone.
func CheckAbsent(path string) error {
	for {
		if _, err := os.Lstat(path); err == nil {
			// The first name on the way up that is there.
			if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%s is a link, and its target is not there", path)
			}
			return nil
		}
		folder := filepath.Dir(path)
		if folder == path {
			return fmt.Errorf("%s is not there", path)
		}
		path = folder
	}
}

func invalidConfig(path string, err error) error {
	return fmt.Errorf("invalid config %s: %w", path, err)
}

// parse decodes and validates data, the contents of a config file. home is as
// Load takes it. A file that names no port leaves cfg.Port zero, for the
// platform to supply; an explicit port is validated here, so port 0 is still
// refused.
func parse(data []byte, home string) (Config, error) {
	file := configFile{Config: Defaults()}
	if err := decodeStrict(trimBOM(data), &file); err != nil {
		return Config{}, err
	}
	cfg := file.Config
	cfg.Accounts, cfg.Projects = file.Accounts, file.Projects
	if file.Port.set {
		cfg.Port = file.Port.value
		if err := ValidatePort(cfg.Port); err != nil {
			return Config{}, err
		}
	}
	cfg.trimNames()
	if err := cfg.validate(home); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// namedPort returns the port in data, the contents of a config file that parse
// refuses, or 0 when data is not one JSON object, or names no valid port or more
// than one: which of two was meant is not certain in a file with a fault.
func namedPort(data []byte) int {
	var file struct {
		Port optionalPort `json:"port"`
	}
	err := decodeOne(json.NewDecoder(bytes.NewReader(trimBOM(data))), &file)
	if err != nil || file.Port.again || ValidatePort(file.Port.value) != nil {
		return 0
	}
	return file.Port.value
}

// trimNames drops the spaces around the names in the config. They are no part
// of what is shown, so a blank label is unset, a blank plan names none and a
// blank purpose gives none.
func (c *Config) trimNames() {
	for i := range c.Accounts {
		account := &c.Accounts[i]
		account.Label = strings.TrimSpace(account.Label)
		account.Purpose = strings.TrimSpace(account.Purpose)
		account.Plan = strings.TrimSpace(account.Plan)
	}
	for i := range c.Projects {
		c.Projects[i].Account = strings.TrimSpace(c.Projects[i].Account)
	}
}

// ValidatePort reports whether port can be the dashboard's port: one outside
// the privileged range.
func ValidatePort(port int) error {
	if port < minPort || port > maxPort {
		return fmt.Errorf("port %d is outside %d-%d", port, minPort, maxPort)
	}
	return nil
}

// validate reports the first setting that is out of range, naming its key. The
// port is validated by parse, which alone knows whether the file named one.
func (c Config) validate(home string) error {
	if !slices.Contains(openModes, c.OpenOnStart) {
		return fmt.Errorf("openOnStart %q is not one of %q, %q or %q",
			c.OpenOnStart, OpenOncePerLogin, OpenAlways, OpenNever)
	}
	if strings.TrimSpace(c.Browser) == "" {
		return errors.New("browser must not be empty")
	}
	if !slices.Contains(profileModes, c.BrowserProfile) {
		return fmt.Errorf("browserProfile %q is not one of %q or %q", c.BrowserProfile, ProfileDedicated, ProfileDefault)
	}
	if c.IdleExitMinutes < 0 {
		return fmt.Errorf("idleExitMinutes %d is below 0", c.IdleExitMinutes)
	}
	if c.RetentionDays < 1 {
		return fmt.Errorf("retentionDays %d is below 1", c.RetentionDays)
	}
	if err := c.Alerts.validate(); err != nil {
		return err
	}
	return c.validateAccountMap(home)
}

// validateAccountMap reports the first fault in the accounts, and then in the
// projects, naming its key.
func (c Config) validateAccountMap(home string) error {
	first := make(map[domain.ConfigDir]int, len(c.Accounts))
	for i, account := range c.Accounts {
		if err := account.validate(home); err != nil {
			return fmt.Errorf("accounts[%d].%w", i, err)
		}
		dir := account.Dir(home)
		if j, seen := first[dir]; seen {
			return fmt.Errorf("accounts[%d].configDir duplicates accounts[%d]", i, j)
		}
		first[dir] = i
	}
	_, err := c.projectMap(home)
	return err
}

func (a AlertSettings) validate() error {
	if a.WeeklyPct < 0 || a.WeeklyPct > 100 {
		return fmt.Errorf("alerts.weeklyPct %v is outside 0-100", a.WeeklyPct)
	}
	if a.ContextPct < 0 || a.ContextPct > 100 {
		return fmt.Errorf("alerts.contextPct %v is outside 0-100", a.ContextPct)
	}
	if a.NeedsYouSeconds < 1 {
		return fmt.Errorf("alerts.needsYouSeconds %d is below 1", a.NeedsYouSeconds)
	}
	return nil
}

// Dir returns the key of the account's config dir: ConfigDir, with a leading
// ~/ or ~\ read as home, normalized as ResolveConfigDir normalizes
// CLAUDE_CONFIG_DIR. Unlike that variable, which Claude Code reads without
// expanding it, a config file is written by hand, where ~ is the usual way
// to name the home directory. ConfigDir itself stays as the user wrote it,
// for display.
func (a AccountSetting) Dir(home string) domain.ConfigDir {
	return ResolveConfigDir(a.expanded(home), home)
}

// Folder returns the path of the account's config dir, as CLAUDE_CONFIG_DIR
// takes it: the folder that Dir is the key of, absolute, clean and in the
// letter case the user wrote.
func (a AccountSetting) Folder(home string) string {
	return absConfigDir(a.expanded(home), home)
}

// expanded returns ConfigDir with a leading ~/ or ~\ read as home.
func (a AccountSetting) expanded(home string) string {
	path, _ := underHome(a.ConfigDir, home)
	return path
}

// ExpandHome returns dir with a leading ~/ or ~\ read as home, and any other
// dir as it is. A dir that has one is an error when home is empty, not known.
func ExpandHome(dir, home string) (string, error) {
	path, fromHome := underHome(dir, home)
	if fromHome && home == "" {
		return "", fmt.Errorf("%q starts from the home directory, which is not known", dir)
	}
	return path, nil
}

// underHome returns dir with a leading ~/ or ~\ read as home, and whether it
// had one.
func underHome(dir, home string) (string, bool) {
	for _, prefix := range []string{"~/", `~\`} {
		if rest, ok := strings.CutPrefix(dir, prefix); ok {
			return filepath.Join(home, rest), true
		}
	}
	return dir, false
}

// validate's errors start with the key within the account, so the caller
// prefixes them with the account's position. A relative configDir is refused
// rather than resolved against whatever directory the server started in.
func (a AccountSetting) validate(home string) error {
	if strings.TrimSpace(a.ConfigDir) == "" {
		return errors.New("configDir must not be empty")
	}
	if _, err := ExpandHome(a.ConfigDir, home); err != nil {
		return fmt.Errorf("configDir %w", err)
	}
	if _, fromHome := underHome(a.ConfigDir, home); !fromHome && !filepath.IsAbs(a.ConfigDir) {
		return fmt.Errorf("configDir %q must be an absolute path or start with ~/", a.ConfigDir)
	}
	if err := checkLine("label", a.Label, maxLabelLength); err != nil {
		return err
	}
	if err := checkLine("purpose", a.Purpose, maxPurposeLength); err != nil {
		return err
	}
	if err := checkLength("plan", a.Plan, maxPlanLength); err != nil {
		return err
	}
	if a.DailyBudgetUSD < 0 {
		return fmt.Errorf("dailyBudgetUSD %v is below 0", a.DailyBudgetUSD)
	}
	for i, grant := range a.Credits {
		if err := grant.validate(); err != nil {
			return fmt.Errorf("credits[%d].%w", i, err)
		}
	}
	return nil
}

// checkLine reports whether text, the value of key, can be shown as a line of
// at most limit characters. It refuses control and format characters and the
// two Unicode line separators: none shows as a character of its own, and they
// can break the line or make it read as something else. The two zero-width
// joiners are format characters that it takes.
//
// Every code point counts as a character, a joiner too, so an emoji made of
// four others and the three joiners between them counts as seven.
func checkLine(key, text string, limit int) error {
	if err := checkLength(key, text, limit); err != nil {
		return err
	}
	for _, r := range text {
		if !isJoiner(r) && unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) {
			return fmt.Errorf("%s holds the invisible character %U", key, r)
		}
	}
	return nil
}

// isJoiner reports whether r is one of the two zero-width joiners. They hold
// an emoji of several together, and belong to the spelling of ordinary words
// in Persian and in several scripts of India.
func isJoiner(r rune) bool { return r == '\u200c' || r == '\u200d' }

func checkLength(key, text string, limit int) error {
	if n := utf8.RuneCountInString(text); n > limit {
		return fmt.Errorf("%s is %d characters, more than %d", key, n, limit)
	}
	return nil
}

// UnmarshalJSON reads a grant as Config's other keys are read, refusing keys
// it does not define, and names addedAt when its time cannot be read.
func (g *CreditGrant) UnmarshalJSON(data []byte) error {
	var fields struct {
		USD     float64         `json:"usd"`
		AddedAt json.RawMessage `json:"addedAt"`
	}
	if err := decodeStrict(data, &fields); err != nil {
		return err
	}
	var addedAt time.Time
	if len(fields.AddedAt) > 0 {
		var text string
		if err := decodeStrict(fields.AddedAt, &text); err != nil {
			return inKey("addedAt", err)
		}
		if err := json.Unmarshal(fields.AddedAt, &addedAt); err != nil {
			return inKey("addedAt", fmt.Errorf("%q is not a time with its offset, such as %q", text, grantTimeExample))
		}
	}
	*g = CreditGrant{USD: fields.USD, AddedAt: addedAt}
	return nil
}

// grantTimeExample shows the form a grant's addedAt takes.
const grantTimeExample = "2026-11-21T12:00:00-08:00"

func (g CreditGrant) validate() error {
	if !(g.USD > 0) {
		return fmt.Errorf("usd %v is not above 0", g.USD)
	}
	if g.AddedAt.IsZero() {
		return errors.New("addedAt must be set")
	}
	return nil
}
