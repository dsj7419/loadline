package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/dsj7419/loadline/internal/projectmap"
)

// Why AccountByLabel finds no account. The errors it returns wrap these, and
// put the label in front of them.
var (
	ErrNoSuchAccount  = errors.New("names no account")
	ErrAmbiguousLabel = errors.New("names more than one account")
)

// ProjectSetting assigns project folders to an account.
type ProjectSetting struct {
	// Path is a pattern of package projectmap: an absolute path, or one that
	// starts with ~/. It assigns the folders it matches and all below them.
	Path string `json:"path"`
	// Account is the label of the account they belong to, in any letter case.
	Account string `json:"account"`
}

// AccountByLabel returns the account with label, whatever its letter case, the
// spaces around it and the zero-width joiners in it: labels that differ in
// nothing else look alike, so they count as one. Its error wraps
// ErrNoSuchAccount, and lists the labels there are, or ErrAmbiguousLabel, and
// lists the accounts that share label. An account without a label is never
// found.
func (c Config) AccountByLabel(label string) (AccountSetting, error) {
	label = strings.TrimSpace(label)
	key := labelKey(label)
	var (
		found             AccountSetting
		labels, sameLabel []string
	)
	for i, account := range c.Accounts {
		accountKey := labelKey(account.Label)
		if accountKey == "" {
			continue
		}
		labels = append(labels, quoteLabel(account.Label))
		if strings.EqualFold(accountKey, key) {
			found = account
			sameLabel = append(sameLabel, fmt.Sprintf("accounts[%d] %s", i, quoteLabel(account.Label)))
		}
	}
	switch {
	case len(sameLabel) == 1:
		return found, nil
	case len(sameLabel) > 1:
		return AccountSetting{}, fmt.Errorf("%s %w: %s", quoteLabel(label), ErrAmbiguousLabel, strings.Join(sameLabel, ", "))
	case len(labels) == 0:
		labels = []string{"none"}
	}
	return AccountSetting{}, fmt.Errorf("%s %w; the accounts with labels are %s", quoteLabel(label), ErrNoSuchAccount, strings.Join(labels, ", "))
}

// labelKey returns the part of label that tells it from others, but for its
// letter case.
func labelKey(label string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if isJoiner(r) {
			return -1
		}
		return r
	}, label))
}

// joinersAsTheyAre puts back the joiners that strconv.Quote escapes. It reads
// an escaped backslash first, so that the letters after one are left alone.
var joinersAsTheyAre = strings.NewReplacer(`\\`, `\\`, `\u200c`, "\u200c", `\u200d`, "\u200d")

// quoteLabel quotes label for an error as %q does, but shows the joiners in it
// as they are, so that an emoji or a word reads as the user wrote it.
func quoteLabel(label string) string { return joinersAsTheyAre.Replace(strconv.Quote(label)) }

// ProjectMap returns the map of Projects, which says which account a folder
// belongs to. home is the user's home directory, which a project's path may
// start from. An error names the key it is about, as projects[2].path. A path
// that can match no folder on this system is an error too: the folder it was
// meant for would belong to no account, or to another, and nothing would say
// so.
func (c Config) ProjectMap(home string) (*projectmap.Map, error) {
	entries := make([]projectmap.Entry, len(c.Projects))
	for i, project := range c.Projects {
		pattern, err := project.pattern(home)
		if err != nil {
			return nil, fmt.Errorf("projects[%d].path %w", i, err)
		}
		if strings.TrimSpace(project.Account) == "" {
			return nil, fmt.Errorf("projects[%d].account must not be empty", i)
		}
		account, err := c.AccountByLabel(project.Account)
		if err != nil {
			return nil, fmt.Errorf("projects[%d].account %w", i, err)
		}
		entries[i] = projectmap.Entry{Path: project.Path, Pattern: pattern, Account: account.Dir(home)}
	}

	projects, err := projectmap.New(entries)
	var refused *projectmap.EntryError
	switch {
	case errors.As(err, &refused):
		return nil, fmt.Errorf("projects[%d].path: %w", refused.Index, refused.Err)
	case err != nil:
		return nil, fmt.Errorf("projects: %w", err)
	}
	return projects, nil
}

// LoadAccountMap reads from the config file at path what a program needs to
// start Claude Code in the account a folder belongs to: Accounts, Projects
// and ClaudePath. Every other field of cfg has its default value, whatever the
// file says. A missing file gives Defaults. home is as Load takes it.
//
// It tells two kinds of fault apart. err means that the map cannot be relied
// on, so the caller must not go on as if no account were assigned: the file
// cannot be read or is not one JSON object, or accounts or projects hold
// something that Load refuses, an unknown key included. warning is Load's
// error when the fault lies in any other key, whose value has no part in the
// choice of an account: the caller can report it and go on with cfg. A
// claudePath that is not a string is one of these, and is left empty.
func LoadAccountMap(path, home string) (cfg Config, warning, err error) {
	data, found, err := readConfig(path)
	if err != nil {
		return Config{}, nil, err
	}
	if !found {
		return Defaults(), nil, nil
	}
	cfg, err = parseAccountMap(data, home)
	if err != nil {
		return Config{}, nil, invalidConfig(path, err)
	}
	if _, err := parse(data, home); err != nil {
		warning = invalidConfig(path, err)
	}
	return cfg, warning, nil
}

// parseAccountMap decodes and validates the accounts and the projects in data
// as parse does, takes a claudePath that is a string, and passes over every
// other key.
func parseAccountMap(data []byte, home string) (Config, error) {
	var file accountMapFile
	if err := decodeOne(json.NewDecoder(bytes.NewReader(trimBOM(data))), &file); err != nil {
		return Config{}, err
	}

	cfg := Defaults()
	cfg.Accounts, cfg.Projects, cfg.ClaudePath = file.Accounts, file.Projects, string(file.ClaudePath)
	cfg.trimNames()
	if err := cfg.validateAccountMap(home); err != nil {
		return Config{}, err
	}
	return cfg, nil
}
