package config_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsj7419/loadline/internal/config"
	"github.com/dsj7419/loadline/internal/jsonedit"
)

// value is a JSON value in the making. How it is written is part of it, so a
// config without one of its keys is written as the one with it is.
type value struct {
	raw     string // a scalar as the file spells it; empty for the others
	list    bool
	oneLine bool // written on one line, in a file that has more
	keys    []string
	items   []value
}

func (v *value) set(key string, item value) {
	v.keys = append(v.keys, key)
	v.items = append(v.items, item)
}

func (v *value) unset(i int) {
	v.keys, v.items = slices.Delete(v.keys, i, i+1), slices.Delete(v.items, i, i+1)
}

func (v *value) shuffle(r *rand.Rand) {
	r.Shuffle(len(v.items), func(i, j int) {
		v.keys[i], v.keys[j] = v.keys[j], v.keys[i]
		v.items[i], v.items[j] = v.items[j], v.items[i]
	})
}

// style is how a file is laid out.
type style struct {
	bom, end     bool
	newline      string
	indent       string // empty for a file on one line
	colon, comma string // the separators within a line
}

func (s style) file(root value) string {
	var b strings.Builder
	if s.bom {
		b.WriteString("\xef\xbb\xbf")
	}
	s.write(&b, root, "", s.indent == "")
	if s.end {
		b.WriteString(s.newline)
	}
	return b.String()
}

func (s style) write(b *strings.Builder, v value, indent string, oneLine bool) {
	if v.raw != "" {
		b.WriteString(v.raw)
		return
	}
	brackets := "{}"
	if v.list {
		brackets = "[]"
	}
	oneLine = oneLine || v.oneLine
	inner := indent + s.indent
	b.WriteByte(brackets[0])
	for i, item := range v.items {
		switch {
		case !oneLine && i > 0:
			b.WriteString("," + s.newline + inner)
		case !oneLine:
			b.WriteString(s.newline + inner)
		case i > 0:
			b.WriteString(s.comma)
		}
		if !v.list {
			b.WriteString(v.keys[i] + s.colon)
		}
		s.write(b, item, inner, oneLine)
	}
	if !oneLine && len(v.items) > 0 {
		b.WriteString(s.newline + indent)
	}
	b.WriteByte(brackets[1])
}

// maker makes up configs that Load reads.
type maker struct{ *rand.Rand }

func (m maker) chance(percent int) bool { return m.IntN(100) < percent }

func oneOf[T any](m maker, from ...T) T { return from[m.IntN(len(from))] }

// quote spells text as one of the strings JSON has for it.
func (m maker) quote(text string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range text {
		switch {
		case r <= 0xffff && m.chance(15):
			fmt.Fprintf(&b, `\u%04x`, r)
		case r == '/' && m.chance(20):
			b.WriteString(`\/`)
		default:
			b.WriteString(jsonedit.Escape(string(r)))
		}
	}
	b.WriteByte('"')
	return b.String()
}

func (m maker) str(text string) value { return value{raw: m.quote(text)} }

// key spells the name of a key in one of the ways Load takes it.
func (m maker) key(name string) string {
	switch m.IntN(10) {
	case 0:
		name = strings.ToUpper(name)
	case 1:
		name = strings.ToLower(name)
	case 2:
		name = strings.ToUpper(name[:1]) + name[1:]
	case 3:
		return m.quote(name)
	}
	return `"` + name + `"`
}

// awkward are texts that look like JSON or like a path in it, or that JSON has
// more than one spelling for.
var awkward = []string{
	"", " ", `"accounts": [`, `]}`, `}, {`, `\`, `\"`, `a\\b`, "n\u00e9 \u4ed5\u4e8b \U0001f4bc", "<a> & 'b'", "accounts.0.label", "*", "#",
}

func (m maker) text() string { return oneOf(m, awkward...) + oneOf(m, awkward...) }

func (m maker) object(oneLine int) value { return value{oneLine: m.chance(oneLine)} }

func (m maker) list(oneLine int) value { return value{list: true, oneLine: m.chance(oneLine)} }

func (m maker) account(i int) value {
	account := m.object(40)
	name := fmt.Sprintf(".claude-%d", i)
	account.set(m.key("configDir"), m.str(oneOf(m, "~/"+name, "~/x/../"+name+"/", abs(name))))
	if m.chance(80) {
		// The number makes it another label than any before.
		account.set(m.key("label"), m.str(fmt.Sprint(i, oneOf(m, awkward...))))
	}
	if m.chance(50) {
		account.set(m.key("purpose"), oneOf(m, m.str(m.text()), value{raw: "null"}))
	}
	if m.chance(30) {
		account.set(m.key("plan"), m.str(m.text()))
	}
	if m.chance(30) {
		account.set(m.key("dailyBudgetUSD"), value{raw: oneOf(m, "0", "5", "25.50", "1e2", "0.1E+1")})
	}
	if m.chance(40) {
		credits := m.list(30)
		for range m.IntN(3) {
			grant := m.object(70)
			grant.set(m.key("usd"), value{raw: oneOf(m, "20", "7.50", "1e1")})
			grant.set(m.key("addedAt"), m.str(oneOf(m, "2026-11-21T12:00:00-08:00", "2026-11-22T09:30:00Z")))
			grant.shuffle(m.Rand)
			credits.items = append(credits.items, grant)
		}
		account.set(m.key("credits"), credits)
	}
	account.shuffle(m.Rand)
	return account
}

// config makes up a config of n accounts, or without a list of them if n is
// below 0, and returns the place of that list in it, or -1.
func (m maker) config(n int) (root value, accounts int) {
	root = m.object(5)
	for _, setting := range [][2]string{{"port", "9000"}, {"appWindow", "false"}, {"idleExitMinutes", "0"}, {"retentionDays", "7"}} {
		if m.chance(30) {
			root.set(m.key(setting[0]), value{raw: setting[1]})
		}
	}
	if m.chance(50) {
		root.set(m.key("browser"), m.str("x"+m.text()))
	}
	if m.chance(50) {
		root.set(m.key("claudePath"), m.str(m.text()+"\t"))
	}
	if m.chance(50) {
		alerts := m.object(50)
		alerts.set(m.key("weeklyPct"), value{raw: "75.50"})
		alerts.set(m.key("needsYouSeconds"), value{raw: "45"})
		root.set(m.key("alerts"), alerts)
	}
	const mark = "accounts"
	if n >= 0 {
		list := m.list(20)
		for i := range n {
			list.items = append(list.items, m.account(i))
		}
		if n == 0 && m.chance(50) {
			list = value{raw: "null"}
		}
		root.set(mark, list)
	}
	root.shuffle(m.Rand)
	accounts = slices.Index(root.keys, mark)
	if accounts >= 0 {
		root.keys[accounts] = m.key(mark)
	}
	return root, accounts
}

func (m maker) style() style {
	return style{
		bom:     m.chance(20),
		end:     m.chance(70),
		newline: oneOf(m, "\n", "\r\n"),
		indent:  oneOf(m, "  ", "    ", "\t", ""),
		colon:   oneOf(m, ":", ": ", " : "),
		comma:   oneOf(m, ",", ", ", " ,\t"),
	}
}

// parts is a config file cut up by encoding/json alone, which has no part in
// how the edits find their way.
type parts struct {
	keys    int    // how many keys the top level has
	listed  bool   // whether accounts is one of them
	entries []span // the entries of accounts
}

type span struct{ start, end int }

func cut(t *testing.T, file string) parts {
	t.Helper()
	body := strings.TrimPrefix(file, "\xef\xbb\xbf")
	bom := len(file) - len(body)
	decoder := json.NewDecoder(strings.NewReader(body))
	next := func() span {
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			t.Fatalf("cut up %q: %v", file, err)
		}
		end := bom + int(decoder.InputOffset())
		return span{start: end - len(raw), end: end}
	}
	token := func() json.Token {
		token, err := decoder.Token()
		if err != nil {
			t.Fatalf("cut up %q: %v", file, err)
		}
		return token
	}
	var p parts
	token()
	for decoder.More() {
		p.keys++
		if !strings.EqualFold(fmt.Sprint(token()), "accounts") {
			next()
			continue
		}
		p.listed = true
		if token() == json.Delim('[') {
			for decoder.More() {
				p.entries = append(p.entries, next())
			}
			token()
		}
	}
	return p
}

// members returns the keys and values of an object as they are spelled, but for
// its label and its purpose.
func members(t *testing.T, object string) []string {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(object))
	if _, err := decoder.Token(); err != nil {
		t.Fatal(err)
	}
	var found []string
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			t.Fatal(err)
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			t.Fatal(err)
		}
		if name := fmt.Sprint(key); !strings.EqualFold(name, "label") && !strings.EqualFold(name, "purpose") {
			found = append(found, name+": "+string(raw))
		}
	}
	return found
}

// isInserted reports whether after is before with one piece put in.
func isInserted(before, after string) bool {
	if len(after) <= len(before) {
		return false
	}
	start := 0
	for start < len(before) && before[start] == after[start] {
		start++
	}
	return strings.HasSuffix(after, before[start:])
}

// Whatever the config and its layout, adding an account puts in one piece of
// text, and removing it takes that piece out.
func TestEditAccounts_AddingAndRemovingChangesNothingElse(t *testing.T) {
	m := maker{rand.New(rand.NewPCG(2026, 1224))} //nolint:gosec // G404: a fixed seed makes every run check the same cases
	for i := range 1000 {
		n, s := m.IntN(5)-1, m.style()
		root, accounts := m.config(n)
		before := s.file(root)
		account := config.AccountSetting{ConfigDir: "~/.claude-new", Label: "New", Purpose: "x" + strings.TrimSpace(m.text())}

		added, change := mustAdd(t, before, account)

		want := slices.Concat(mustLoad(t, before).Accounts, []config.AccountSetting{account})
		if got := mustLoad(t, added).Accounts; change != config.AccountAdded || !reflect.DeepEqual(got, want) {
			t.Fatalf("case %d: AddAccount(%q)\n= change %d, %q", i, before, change, added)
		}
		// A null gives way to a list, and any other file keeps all it holds.
		null := n == 0 && root.items[accounts].raw != ""
		if !null && !isInserted(before, added) {
			t.Fatalf("case %d: AddAccount(%q)\n= %q,\nwhich isn't one insertion", i, before, added)
		}
		if strings.Contains(before, "\r\n") != strings.Contains(added, "\r\n") ||
			strings.Contains(before, "\r\n") && strings.Count(added, "\n") != strings.Count(added, "\r\n") {
			t.Fatalf("case %d: AddAccount(%q)\n= %q,\nwhich has other line ends", i, before, added)
		}

		back := before
		if n == 0 {
			// The list goes with its last account.
			root.unset(accounts)
			back = s.file(root)
		}
		if removed := mustRemove(t, added, account.ConfigDir); removed != back {
			t.Fatalf("case %d: adding to\n%q gives\n%q, and removing\n%q, want\n%q", i, before, added, removed, back)
		}
	}
}

// Changing or removing an account leaves every byte outside its entry, and
// changing it leaves all in the entry but the label and the purpose.
func TestEditAccounts_AnEditStaysInsideItsEntry(t *testing.T) {
	m := maker{rand.New(rand.NewPCG(1224, 2026))} //nolint:gosec // G404: a fixed seed makes every run check the same cases
	updated := 0
	for i := range 1000 {
		n, s := 1+m.IntN(4), m.style()
		root, accounts := m.config(n)
		before := s.file(root)
		at := m.IntN(n)
		account := mustLoad(t, before).Accounts[at]
		if account.Label == "" {
			account.Label = "New"
		}
		account.Purpose = "x" + m.text()

		after, change := mustAdd(t, before, account)

		if change == config.AccountUpdated {
			updated++
		}
		was, is := cut(t, before), cut(t, after)
		if len(was.entries) != n || len(is.entries) != n {
			t.Fatalf("case %d: AddAccount(%q)\n= %q, want %d accounts in it", i, before, after, n)
		}
		old, entry := was.entries[at], is.entries[at]
		if before[:old.start] != after[:entry.start] || before[old.end:] != after[entry.end:] {
			t.Fatalf("case %d: AddAccount(%q)\n= %q,\nwhich differs outside accounts[%d]", i, before, after, at)
		}
		if got, want := members(t, after[entry.start:entry.end]), members(t, before[old.start:old.end]); !slices.Equal(got, want) {
			t.Fatalf("case %d: AddAccount(%q)\n= %q,\nwhose accounts[%d] holds %q, want %q", i, before, after, at, got, want)
		}

		list := &root.items[accounts]
		list.items = slices.Delete(list.items, at, at+1)
		if n == 1 {
			root.unset(accounts)
		}
		if got, want := mustRemove(t, before, account.ConfigDir), s.file(root); got != want {
			t.Fatalf("case %d: RemoveAccount(%q, %s)\n= %q, want\n%q", i, before, account.ConfigDir, got, want)
		}
	}
	if updated < 900 {
		t.Errorf("only %d of the edits changed an account", updated)
	}
}

// FuzzEditAccounts adds an account to a config file that holds arbitrary bytes.
// It gives an error and nothing else, or a file that Load reads, with the
// account and everything that was there. Adding it again changes nothing, and
// removing it gives the first bytes back.
func FuzzEditAccounts(f *testing.F) {
	for _, seed := range loadSeeds {
		f.Add([]byte(seed), "Clients")
	}
	fixtures, err := filepath.Glob(filepath.Join("testdata", "edit", "*.json"))
	if err != nil || len(fixtures) == 0 {
		f.Fatalf("found the fixtures %q, %v", fixtures, err)
	}
	for _, fixture := range fixtures {
		data, err := os.ReadFile(fixture)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(data, `a "b" \ c`)
	}
	path := filepath.Join(f.TempDir(), "config.json")
	load := func(t *testing.T, data []byte) (config.Config, error) {
		t.Helper()
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write config: %v", err)
		}
		return config.Load(path, home)
	}

	f.Fuzz(func(t *testing.T, data []byte, purpose string) {
		if data == nil {
			data = []byte{} // nil is a file that isn't there
		}
		account := config.AccountSetting{ConfigDir: "~/.claude-new", Label: "New", Purpose: purpose}
		before, loadErr := load(t, data)

		out, change, err := config.AddAccount(data, account, home)
		if err != nil {
			if out != nil || change != config.AccountUnchanged {
				t.Fatalf("AddAccount(%q) = %q, change %d with the error %v", data, out, change, err)
			}
			return
		}
		if loadErr != nil {
			t.Fatalf("AddAccount(%q) = %q, though Load says %v", data, out, loadErr)
		}
		after, err := load(t, out)
		if err != nil {
			t.Fatalf("AddAccount(%q) = %q, which Load refuses: %v", data, out, err)
		}
		if again, change, err := config.AddAccount(out, account, home); err != nil || change != config.AccountUnchanged || !bytes.Equal(again, out) {
			t.Fatalf("AddAccount(%q) = %q, and again %q, change %d, %v", data, out, again, change, err)
		}
		if change != config.AccountAdded {
			return // the file lists the folder already
		}

		account.Purpose = strings.TrimSpace(purpose)
		if want := append(slices.Clone(before.Accounts), account); !reflect.DeepEqual(after.Accounts, want) {
			t.Fatalf("AddAccount(%q) = %q, which holds the accounts %+v, want %+v", data, out, after.Accounts, want)
		}
		if after.Accounts = before.Accounts; !reflect.DeepEqual(after, before) {
			t.Fatalf("AddAccount(%q) = %q, which reads as %+v, want %+v", data, out, after, before)
		}

		back, removed, err := config.RemoveAccount(out, account.Dir(home), home)
		if err != nil || !removed {
			t.Fatalf("RemoveAccount(%q) = %t, %v", out, removed, err)
		}
		if p := cut(t, string(data)); p.keys > 0 && (!p.listed || len(p.entries) > 0) {
			if !bytes.Equal(back, data) {
				t.Fatalf("adding to and removing from %q gives %q", data, back)
			}
			return
		}
		// An empty list goes with its key, and an empty object loses the space
		// in it.
		before.Accounts = nil
		if got, err := load(t, back); err != nil || !reflect.DeepEqual(got, before) {
			t.Fatalf("adding to and removing from %q gives %q, which reads as %+v, %v", data, back, got, err)
		}
	})
}
