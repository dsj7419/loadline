package config

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/domain"
	"github.com/dsj7419/loadline/internal/fspath"
	"github.com/dsj7419/loadline/internal/jsonedit"
)

// AccountChange is what AddAccount did to a config.
type AccountChange uint8

const (
	// AccountUnchanged is an account that was there with all that was asked for.
	AccountUnchanged AccountChange = iota
	// AccountAdded is an account that wasn't there.
	AccountAdded
	// AccountUpdated is an account that was there and has another purpose now,
	// or a label where it had none.
	AccountUpdated
)

// Why an edit of the accounts is refused. The errors that wrap the first three
// name a label and the account that has it, and those that wrap the last one
// the folder.
var (
	ErrLabelTaken   = errors.New("names another account")
	ErrLabelDiffers = errors.New("is not the account's label")
	ErrAccountInUse = errors.New("is in use")
	ErrMainAccount  = errors.New("the main account's folder")
)

// AddAccount returns the config file that holds data with an account for the
// folder a.ConfigDir. nil stands for a file that isn't there, and gives a new
// one. home is as Load takes it.
//
// When accounts has an entry for the folder (see Config.AccountAt), AddAccount
// sets its purpose, if a has one, and its label, if the entry has none. A label
// that isn't the entry's is ErrLabelDiffers. Otherwise it adds an entry with
// a's ConfigDir as given, its Label, and its Purpose if there is one. a must
// have a label, and one that another account has is ErrLabelTaken. Nothing else
// in a counts.
//
// The main account is meant only by its own folder, ~/.claude. Another one
// that is the same by SameConfigDir is ErrMainAccount.
//
// What Load reads from the rest of the file stays, and so does every byte of
// it, except that a null for accounts gives way to a list, and that an empty
// list or object loses the space inside. A file that Load refuses, or that has
// a key twice, is refused.
func AddAccount(data []byte, a AccountSetting, home string) ([]byte, AccountChange, error) {
	a = AccountSetting{ConfigDir: a.ConfigDir, Label: strings.TrimSpace(a.Label), Purpose: strings.TrimSpace(a.Purpose)}
	if err := a.validate(home); err != nil {
		return nil, AccountUnchanged, err
	}
	if labelKey(a.Label) == "" {
		return nil, AccountUnchanged, errors.New("label must not be empty")
	}
	if err := a.checkUTF8(); err != nil {
		return nil, AccountUnchanged, err
	}
	dir, usual := a.Dir(home), ResolveConfigDir("", home)
	if dir != usual && SameConfigDir(dir, usual) {
		return nil, AccountUnchanged, sameAsMain(a.ConfigDir)
	}
	if data == nil {
		data = []byte("{}\n")
	}
	edit, err := editAccounts(data, home)
	if err != nil {
		return nil, AccountUnchanged, err
	}
	i, err := edit.find(dir)
	if err != nil {
		return nil, AccountUnchanged, err
	}

	change := AccountAdded
	if i < 0 {
		err = edit.add(a)
	} else {
		change, err = edit.update(i, a)
	}
	if err != nil {
		return nil, AccountUnchanged, err
	}
	if change == AccountUnchanged {
		return data, AccountUnchanged, nil
	}
	out, err := edit.finish()
	if err != nil {
		return nil, AccountUnchanged, err
	}
	return out, change, nil
}

// RemoveAccount returns the config file that holds data without the account
// whose folder has the key dir (see Config.AccountAt), and whether there was
// one. If there was none, it returns data. The entry goes with everything in
// it, and the list with its last entry. An account that projects names is
// ErrAccountInUse. home is as Load takes it.
//
// It never takes out the main account. A folder that is the main
// account's by SameConfigDir is ErrMainAccount, listed or not.
//
// What Load reads from the rest of the file stays, and so does every byte of
// it, except that an object left empty loses the space inside. So removing the
// account that AddAccount added gives the first file back, unless its list was
// empty or null, or it had space in an empty object. A file that Load refuses,
// or that has a key twice, is refused.
func RemoveAccount(data []byte, dir domain.ConfigDir, home string) ([]byte, bool, error) {
	switch usual := ResolveConfigDir("", home); {
	case dir == usual:
		return nil, false, fmt.Errorf("%q is %w", dir, ErrMainAccount)
	case SameConfigDir(dir, usual):
		return nil, false, sameAsMain(string(dir))
	}
	if data == nil {
		return nil, false, nil
	}
	edit, err := editAccounts(data, home)
	if err != nil {
		return nil, false, err
	}
	i, err := edit.find(dir)
	if err != nil {
		return nil, false, err
	}
	if i < 0 {
		return data, false, nil
	}
	if err := edit.remove(i, dir); err != nil {
		return nil, false, err
	}
	out, err := edit.finish()
	return out, err == nil, err
}

// sameAsMain is the error for folder, which is ~/.claude by another path.
func sameAsMain(folder string) error {
	return fmt.Errorf("%q is the same folder as ~/.claude, %w", folder, ErrMainAccount)
}

// checkUTF8 refuses text that JSON can't hold. Encoding would put replacement
// characters in it, and so name another folder.
func (a AccountSetting) checkUTF8() error {
	for _, field := range []struct{ key, text string }{
		{"configDir", a.ConfigDir}, {"label", a.Label}, {"purpose", a.Purpose},
	} {
		if !utf8.ValidString(field.text) {
			return fmt.Errorf("%s %q is not valid UTF-8", field.key, field.text)
		}
	}
	return nil
}

// AccountAt returns the account whose folder has the key dir, and whether there
// is one. It is the account that AddAccount and RemoveAccount mean by that
// folder, though they can refuse to change it.
//
// When no entry has that key, it is the one whose folder is the same by
// SameConfigDir, to which a folder that can't be looked at is another one. It
// is an error if several are. home is as Load takes it.
func (c Config) AccountAt(dir domain.ConfigDir, home string) (AccountSetting, bool, error) {
	if i := c.indexOf(dir, home); i >= 0 {
		return c.Accounts[i], true, nil
	}
	same := c.accountsWhere(func(a AccountSetting) bool { return SameConfigDir(dir, a.Dir(home)) })
	switch len(same) {
	case 0:
		return AccountSetting{}, false, nil
	case 1:
		return c.Accounts[same[0]], true, nil
	}
	return AccountSetting{}, false, c.listedTwice(string(dir), same)
}

// FoldersListedTwice returns an error for each folder that several accounts
// lead to, as AccountAt does for one. A folder that can't be looked at is not
// the same as any other. home is as Load takes it.
//
// On macOS it returns none: Claude Code's sign-in is in the Keychain there,
// under the folder's path, so two paths to a folder can be two accounts.
func (c Config) FoldersListedTwice(home string) []error {
	if runtime.GOOS == "darwin" {
		return nil
	}
	listed := make(map[fspath.FileID][]int)
	for i, account := range c.Accounts {
		if folder, err := fspath.Follow(string(account.Dir(home))); err == nil {
			listed[folder.ID] = append(listed[folder.ID], i)
		}
	}
	var twice []error
	for _, same := range slices.SortedFunc(maps.Values(listed), slices.Compare) {
		if len(same) > 1 {
			twice = append(twice, c.listedTwice(c.Accounts[same[0]].Folder(home), same))
		}
	}
	return twice
}

// listedTwice is the error for the accounts at indexes, which all lead to folder.
func (c Config) listedTwice(folder string, indexes []int) error {
	return fmt.Errorf("several accounts lead to the folder %s: %s; "+
		"only one entry in accounts can stand for a folder, so take out the others", folder, c.nameAccounts(indexes))
}

// indexOf returns the index of the account whose folder has the key dir, or -1.
// Load takes no two of them.
func (c Config) indexOf(dir domain.ConfigDir, home string) int {
	return slices.IndexFunc(c.Accounts, func(a AccountSetting) bool { return a.Dir(home) == dir })
}

// accountsWhere returns the indexes of the accounts that holds takes.
func (c Config) accountsWhere(holds func(AccountSetting) bool) []int {
	var found []int
	for i, account := range c.Accounts {
		if holds(account) {
			found = append(found, i)
		}
	}
	return found
}

// nameAccounts names the accounts at indexes for an error.
func (c Config) nameAccounts(indexes []int) string {
	names := make([]string, len(indexes))
	for n, i := range indexes {
		names[n] = fmt.Sprintf("accounts[%d] %q", i, c.Accounts[i].ConfigDir)
	}
	return strings.Join(names, ", ")
}

// isNamed reports whether label is one that AccountByLabel finds a by.
func (a AccountSetting) isNamed(label string) bool {
	return Config{Accounts: []AccountSetting{a}}.hasLabel(label)
}

// accountEdit is an edit of the accounts in a config file. Its methods change
// the file, and cfg as Load has to read the file afterwards.
type accountEdit struct {
	doc  *jsonedit.Document
	list string // the key of the accounts as the file spells it; empty if it has none
	cfg  Config
	home string
}

func editAccounts(data []byte, home string) (*accountEdit, error) {
	cfg, err := parse(data, home)
	if err != nil {
		return nil, err
	}
	root := gjson.ParseBytes(trimBOM(data))
	if err := checkKeys(root, ""); err != nil {
		return nil, err
	}
	doc, err := jsonedit.Parse(data)
	if err != nil {
		return nil, err
	}
	return &accountEdit{doc: doc, list: spelling(root, "accounts"), cfg: cfg, home: home}, nil
}

// find returns the index of the account that Config.AccountAt finds for dir, or
// -1 if there is none.
func (e *accountEdit) find(dir domain.ConfigDir) (int, error) {
	account, found, err := e.cfg.AccountAt(dir, e.home)
	if err != nil || !found {
		return -1, err
	}
	return e.cfg.indexOf(account.Dir(e.home), e.home), nil
}

// nameFound names account i for an error, when the folder asked for is given,
// with the key dir. The user may not know that the two are one folder.
func (e *accountEdit) nameFound(i int, dir domain.ConfigDir, given string) string {
	name := e.cfg.nameAccounts([]int{i})
	if e.cfg.Accounts[i].Dir(e.home) != dir {
		name += fmt.Sprintf(", the same folder as %q", given)
	}
	return name
}

// add appends a to the accounts.
func (e *accountEdit) add(a AccountSetting) error {
	if err := e.checkFree(a.Label); err != nil {
		return err
	}
	entry, err := jsonedit.Encode(struct {
		ConfigDir string `json:"configDir"`
		Label     string `json:"label"`
		Purpose   string `json:"purpose,omitempty"`
	}{a.ConfigDir, a.Label, a.Purpose})
	if err != nil {
		return err
	}
	e.cfg.Accounts = append(e.cfg.Accounts, a)
	if e.list == "" {
		return e.doc.AppendMember("", "accounts", slices.Concat([]byte("["), entry, []byte("]")))
	}
	if !e.doc.Get(e.list).IsArray() { // null
		if err := e.doc.Set(e.list, []byte("[]")); err != nil {
			return err
		}
	}
	return e.doc.AppendElement(e.list, entry)
}

// update gives account i the label and the purpose of a, as AddAccount says.
func (e *accountEdit) update(i int, a AccountSetting) (AccountChange, error) {
	account, change := &e.cfg.Accounts[i], AccountUnchanged
	switch {
	case labelKey(account.Label) == "":
		if err := e.checkFree(a.Label); err != nil {
			return AccountUnchanged, err
		}
		if err := e.setInEntry(i, "label", a.Label); err != nil {
			return AccountUnchanged, err
		}
		account.Label, change = a.Label, AccountUpdated
	case !account.isNamed(a.Label):
		return AccountUnchanged, fmt.Errorf("%s %w, which is %s: %s",
			QuoteLabel(a.Label), ErrLabelDiffers, QuoteLabel(account.Label), e.nameFound(i, a.Dir(e.home), a.ConfigDir))
	}
	if a.Purpose != "" && a.Purpose != account.Purpose {
		if err := e.setInEntry(i, "purpose", a.Purpose); err != nil {
			return AccountUnchanged, err
		}
		account.Purpose, change = a.Purpose, AccountUpdated
	}
	return change, nil
}

// checkFree returns an ErrLabelTaken if an account has label.
func (e *accountEdit) checkFree(label string) error {
	holders := e.cfg.accountsWhere(func(a AccountSetting) bool { return a.isNamed(label) })
	if len(holders) == 0 {
		return nil
	}
	return fmt.Errorf("%s %w: %s", QuoteLabel(label), ErrLabelTaken, e.cfg.nameAccounts(holders))
}

// setInEntry sets key to text in the entry of account i.
func (e *accountEdit) setInEntry(i int, key, text string) error {
	raw := []byte(jsonedit.Quote(text))
	entry := fmt.Sprintf("%s.%d", e.list, i)
	if written := spelling(e.doc.Get(entry), key); written != "" {
		return e.doc.Set(entry+"."+written, raw)
	}
	return e.doc.AppendMember(entry, key, raw)
}

// remove takes out account i, found for the folder with the key dir, and the
// list if it was the last one.
func (e *accountEdit) remove(i int, dir domain.ConfigDir) error {
	account := e.cfg.Accounts[i]
	var projects []string
	for n, project := range e.cfg.Projects {
		if account.isNamed(project.Account) {
			projects = append(projects, fmt.Sprintf("projects[%d] %q", n, project.Path))
		}
	}
	if len(projects) > 0 {
		return fmt.Errorf("%s %w by %s: %s",
			QuoteLabel(account.Label), ErrAccountInUse, strings.Join(projects, ", "), e.nameFound(i, dir, string(dir)))
	}

	e.cfg.Accounts = slices.Delete(e.cfg.Accounts, i, i+1)
	if len(e.cfg.Accounts) == 0 {
		e.cfg.Accounts = nil
		return e.doc.RemoveMember("", e.list)
	}
	return e.doc.RemoveElement(e.list, i)
}

// finish returns the file, once it is sure that Load reads cfg from it.
func (e *accountEdit) finish() ([]byte, error) {
	out := e.doc.Bytes()
	if err := checkEdit(out, e.cfg, e.home); err != nil {
		return nil, err
	}
	return out, nil
}

// checkEdit returns an error unless Load reads want from out, an edited config
// file.
func checkEdit(out []byte, want Config, home string) error {
	got, err := parse(out, home)
	if err != nil {
		return fmt.Errorf("the edited config would not load: %w", err)
	}
	if !reflect.DeepEqual(got, want) {
		return errors.New("the edited config would not read back as intended")
	}
	return nil
}

// member is a key of a JSON object, with its value.
type member struct {
	key   string
	value gjson.Result
}

// checkKeys refuses an object in value that has a key twice, be it in two
// letter cases, which Load takes for the one key. An edit of the one that Load
// passes over would do nothing. path leads to value.
func checkKeys(value gjson.Result, path string) error {
	if value.IsArray() {
		for i, element := range value.Array() {
			if err := checkKeys(element, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		return nil
	}
	if !value.IsObject() {
		return nil
	}
	var members []member
	value.ForEach(func(key, value gjson.Result) bool {
		members = append(members, member{key.Str, value})
		return true
	})
	for i, m := range members {
		same := []member{m}
		for _, later := range members[i+1:] {
			if strings.EqualFold(later.key, m.key) {
				same = append(same, later)
			}
		}
		if len(same) > 1 {
			return keyTwice(path, same)
		}
		if err := checkKeys(m.value, strings.TrimPrefix(path+"."+m.key, ".")); err != nil {
			return err
		}
	}
	return nil
}

// keyTwice is the error for the object at path, which has one key as each of
// same, two or more. It says which of them Load goes by, so that the user
// doesn't delete that one.
func keyTwice(path string, same []member) error {
	var spellings []string
	for _, m := range same {
		if quoted := fmt.Sprintf("%q", m.key); !slices.Contains(spellings, quoted) {
			spellings = append(spellings, quoted)
		}
	}
	spelled := ""
	if last := len(spellings) - 1; last > 0 {
		spelled = ", as " + strings.Join(spellings[:last], ", ") + " and " + spellings[last]
	}
	return fmt.Errorf("%w%s: Loadline %s", &jsonedit.DuplicateKeyError{Path: path, Key: same[0].key}, spelled, whichCounts(same))
}

// whichCounts says which of the values that one key has Load goes by. The decoder
// passes over null, except for a list, which null empties, and it reads one
// object into the other.
func whichCounts(same []member) string {
	isNull := func(m member) bool { return m.value.Type == gjson.Null }
	nulls, objects := 0, 0
	for _, m := range same {
		switch {
		case isNull(m):
			nulls++
		case m.value.IsObject():
			objects++
		}
	}
	isList := slices.ContainsFunc(same, func(m member) bool { return m.value.IsArray() })
	switch {
	case objects > 1 && nulls > 0:
		return "puts together those that are not null"
	case objects > 1 && len(same) == 2:
		return "puts the two together"
	case objects > 1:
		return "puts them together"
	case isList || !isNull(same[len(same)-1]):
		return "goes by the last one"
	case len(same) == 2:
		return "passes over the one that is null"
	}
	return "goes by the last one that is not null"
}

// spelling returns the key of object that Load reads as key, or "" if it has
// none. Load takes a key in any letter case.
func spelling(object gjson.Result, key string) string {
	found := ""
	object.ForEach(func(k, _ gjson.Result) bool {
		if strings.EqualFold(k.Str, key) {
			found = k.Str
		}
		return found == ""
	})
	return found
}
