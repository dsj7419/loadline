// Package install wires Loadline into a Claude Code settings.json and takes it
// out again: hooks for the session lifecycle, the tap prefix on the status
// line, and the OpenTelemetry environment that reports per-request usage.
//
// Plan and Revert work on bytes and never touch the file system, so a change
// can be shown as a diff before Apply writes it. Their edits are made in place:
// formatting, line endings, a byte-order mark and every value Loadline does not
// own stay as they were, and reverting a plan gives back the original bytes.
package install

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/claudeshell"
	"github.com/dsj7419/loadline/internal/jsonedit"
)

// Options describe the Loadline installation the settings should point at.
type Options struct {
	// Exe is the absolute path of the installed binary, with forward slashes.
	Exe string
	// Port is the loopback port of the ingest endpoint.
	Port int
	// Token authenticates the OpenTelemetry exporter to the ingest endpoint.
	Token string
	// Shell is the shell Claude Code runs the status line with.
	Shell claudeshell.Shell
}

// TokenPlaceholder is the Token to plan with when there is none to read:
// install shows its changes before it creates one, and the doctor shows the
// token in the settings as out of date.
const TokenPlaceholder = "<created-on-install>" //nolint:gosec // G101: a stand-in for a token, not a credential

// The actions of a Change.
const (
	ActionAdd    = "add"
	ActionUpdate = "update"
	ActionRemove = "remove"
	// ActionSkip marks an entry deliberately left alone. It edits nothing.
	ActionSkip = "skip"
)

// Change describes one planned edit.
type Change struct {
	// Path names the value, such as hooks.Stop or env.OTEL_LOGS_EXPORTER.
	Path string
	// Action is ActionAdd, ActionUpdate, ActionRemove or ActionSkip.
	Action string
	// Detail says what the value becomes, or why it is skipped. It never
	// holds the ingest token.
	Detail string
}

// HasEdits reports whether any of the changes edits the file.
func HasEdits(changes []Change) bool {
	return slices.ContainsFunc(changes, func(c Change) bool { return c.Action != ActionSkip })
}

// newStatusLineRefresh is how often, in seconds, a status line that install
// creates refreshes.
const newStatusLineRefresh = 10

// Plan returns settings with Loadline wired in, the changes that makes, and
// warnings about what it had to leave alone:
//
//   - Each hook event Loadline listens to gets an exec-form handler that runs
//     "<Exe> hook", async unless Claude Code has to wait for it. A Loadline
//     handler that is already there is brought up to date in place.
//   - The status line runs through tap in front of the user's own command, in
//     the form o.Shell needs, or tap prints its own line when there is none.
//     A command that starts with loadline but was changed by hand is skipped
//     with a warning.
//   - env gets the OpenTelemetry setup, unless telemetry is already configured
//     by someone else; then it is skipped with a warning. With a header of the
//     user's beside Loadline's, the warning says what is out of date, if
//     anything is.
//
// Planning its own output again gives no edits. Invalid JSON, a hooks or env
// value of the wrong type, or an object with a key twice is
// ErrInvalidSettings.
func Plan(settings []byte, o Options) ([]byte, []Change, []string, error) {
	if err := o.validate(); err != nil {
		return nil, nil, nil, err
	}
	doc, err := parseSettings(settings)
	if err != nil {
		return nil, nil, nil, err
	}

	p := &planner{doc: doc, opts: o}
	for _, step := range []func() error{p.hooks, p.statusLine, p.env} {
		if err := step(); err != nil {
			return nil, nil, nil, err
		}
	}
	return doc.Bytes(), p.changes, p.warnings, nil
}

func (o Options) validate() error {
	if !isAbsoluteSlashPath(o.Exe) {
		return fmt.Errorf("exe %q must be an absolute path with forward slashes", o.Exe)
	}
	if !utf8.ValidString(o.Exe) {
		return fmt.Errorf("exe %q is not valid UTF-8", o.Exe)
	}
	if i := strings.IndexFunc(o.Exe, unquotable); i >= 0 {
		r, _ := utf8.DecodeRuneInString(o.Exe[i:])
		return fmt.Errorf("exe %q holds %q, which the status-line command cannot quote safely", o.Exe, r)
	}
	if o.Port < 1 || o.Port > 65535 {
		return fmt.Errorf("port %d is outside 1-65535", o.Port)
	}
	if o.Token == "" || !utf8.ValidString(o.Token) || strings.ContainsFunc(o.Token, func(r rune) bool {
		return r == ',' || unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return fmt.Errorf("token must be a non-empty word without commas")
	}
	if o.Shell != claudeshell.Bash && o.Shell != claudeshell.PowerShell {
		return fmt.Errorf("unknown shell %d", o.Shell)
	}
	return nil
}

// isAbsoluteSlashPath accepts /path, //server/share/path and C:/path.
func isAbsoluteSlashPath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && (p[0]|0x20 >= 'a' && p[0]|0x20 <= 'z') && p[1] == ':' && p[2] == '/'
}

// unquotable reports whether r means something inside double quotes in bash
// or PowerShell, or cannot appear in a command line at all. PowerShell takes
// the typographic double quotes as quotes too.
func unquotable(r rune) bool {
	switch r {
	case '"', '\\', '`', '$', '\u201c', '\u201d', '\u201e':
		return true
	default:
		return unicode.IsControl(r)
	}
}

type planner struct {
	doc      *jsonedit.Document
	opts     Options
	changes  []Change
	warnings []string
}

func (p *planner) record(path, action, detail string) {
	p.changes = append(p.changes, Change{Path: path, Action: action, Detail: maskHeader(detail)})
}

func (p *planner) skip(path, reason, warning string) {
	p.record(path, ActionSkip, reason)
	p.warnings = append(p.warnings, warning)
}

func (p *planner) hooks() error {
	hooks := p.doc.Get("hooks")
	if !hooks.Exists() {
		if err := p.doc.AppendMember("", "hooks", []byte("{}")); err != nil {
			return err
		}
	} else if !hooks.IsObject() {
		return fmt.Errorf("%w: hooks must be an object", ErrInvalidSettings)
	}

	for _, event := range hookEvents {
		if err := p.hookEvent(event); err != nil {
			return err
		}
	}
	return nil
}

func (p *planner) hookEvent(event hookEvent) error {
	path := "hooks." + event.name
	groups := p.doc.Get(path)
	if groups.Exists() && !groups.IsArray() {
		return fmt.Errorf("%w: %s must be an array", ErrInvalidSettings, path)
	}

	found, repaired, err := p.repairHandlers(path, event, groups)
	switch {
	case err != nil:
		return err
	case repaired:
		p.record(path, ActionUpdate, event.describe())
		return nil
	case found:
		return nil
	}

	group, err := jsonedit.Encode(event.group(p.opts.Exe))
	if err != nil {
		return err
	}
	if groups.Exists() {
		err = p.doc.AppendElement(path, group)
	} else {
		err = p.doc.AppendMember("hooks", event.name, slices.Concat([]byte("["), group, []byte("]")))
	}
	if err != nil {
		return err
	}
	p.record(path, ActionAdd, event.describe())
	return nil
}

// repairHandlers brings every Loadline handler under one event up to date,
// wherever it sits, and reports whether there was one and whether any needed
// repair. A group that holds Loadline's handler and nothing else also has its
// matcher set back to what install writes; a mixed group keeps the matcher the
// user gave it.
func (p *planner) repairHandlers(path string, event hookEvent, groups gjson.Result) (found, repaired bool, _ error) {
	for gi, group := range jsonedit.Elements(groups) {
		handlers := jsonedit.Elements(group.Get("hooks"))
		own := 0
		for hi, handler := range handlers {
			if !isOwnHandler(handler, p.opts.Exe) {
				continue
			}
			own++
			found = true
			fixed, err := p.repairHandler(fmt.Sprintf("%s.%d.hooks.%d", path, gi, hi), event, handler)
			if err != nil {
				return false, false, err
			}
			repaired = repaired || fixed
		}
		if own == 0 || own != len(handlers) {
			continue
		}
		fixed, err := p.repairMatcher(fmt.Sprintf("%s.%d", path, gi), event, group)
		if err != nil {
			return false, false, err
		}
		repaired = repaired || fixed
	}
	return found, repaired, nil
}

// repairMatcher sets a group's matcher back to the one install writes for the
// event, or removes it when install writes none.
func (p *planner) repairMatcher(path string, event hookEvent, group gjson.Result) (bool, error) {
	matcher := group.Get("matcher")
	if event.matcher == "" {
		if !matcher.Exists() {
			return false, nil
		}
		return true, p.doc.RemoveMember(path, "matcher")
	}
	if matcher.Type == gjson.String && matcher.Str == event.matcher {
		return false, nil
	}
	literal := []byte(jsonedit.Quote(event.matcher))
	if matcher.Exists() {
		return true, p.doc.Set(path+".matcher", literal)
	}
	return true, p.doc.AppendMember(path, "matcher", literal)
}

// repairHandler sets each field of a Loadline handler that differs from what
// install writes, and keeps any field the user added, such as a timeout.
func (p *planner) repairHandler(path string, event hookEvent, handler gjson.Result) (bool, error) {
	async := strconv.FormatBool(!event.awaited)
	fields := []struct {
		name  string
		value string
		ok    bool
	}{
		{"type", `"command"`, handler.Get("type").Type == gjson.String && handler.Get("type").Str == "command"},
		{"command", jsonedit.Quote(p.opts.Exe), handler.Get("command").Str == p.opts.Exe},
		{"args", `["` + hookArg + `"]`, isHookArgs(handler.Get("args"))},
		{"async", async, handler.Get("async").Raw == async},
	}
	repaired := false
	for _, field := range fields {
		if field.ok {
			continue
		}
		repaired = true
		fieldPath := path + "." + field.name
		var err error
		if p.doc.Get(fieldPath).Exists() {
			err = p.doc.Set(fieldPath, []byte(field.value))
		} else {
			err = p.doc.AppendMember(path, field.name, []byte(field.value))
		}
		if err != nil {
			return false, err
		}
	}
	return repaired, nil
}

// newStatusLine is the status line install adds when there is none.
type newStatusLine struct {
	Type            string          `json:"type"`
	Command         json.RawMessage `json:"command"`
	RefreshInterval int             `json:"refreshInterval"`
}

func (p *planner) statusLine() error {
	line := p.doc.Get("statusLine")
	if !line.Exists() {
		command, _ := tapCommand{print: true}.literal(p.opts.Exe, p.opts.Shell)
		value, err := jsonedit.Encode(newStatusLine{Type: "command", Command: json.RawMessage(command), RefreshInterval: newStatusLineRefresh})
		if err != nil {
			return err
		}
		if err := p.doc.AppendMember("", "statusLine", value); err != nil {
			return err
		}
		p.record("statusLine", ActionAdd, decodeString(command))
		return nil
	}

	command := line.Get("command")
	if !line.IsObject() || command.Type != gjson.String || hasNoCommand(command.Str) {
		p.skip("statusLine", "it has no command to run",
			"statusLine has no command, so Loadline left it alone and sessions will report only through hooks")
		return nil
	}

	tap, match := parseTapCommand(command.Raw, p.opts.Exe)
	switch match {
	case edited:
		p.skip("statusLine.command", "it starts with loadline but was changed by hand",
			"statusLine.command starts with loadline but not as install wrote it, so Loadline left it alone; "+
				"remove the loadline part to restore your command, then install again")
		return nil
	case foreign:
		tap = tapCommand{original: splitString(command.Raw)}
	case tapped:
		// Rebuilt below for this exe and shell.
	}
	want, refusal := tap.literal(p.opts.Exe, p.opts.Shell)
	if refusal != "" {
		p.skip("statusLine.command", "it "+refusal, "statusLine.command "+refusal+", so Loadline left it alone")
		return nil
	}
	if decodeString(want) == command.Str {
		return nil
	}
	if err := p.doc.Set("statusLine.command", []byte(want)); err != nil {
		return err
	}
	p.record("statusLine.command", ActionUpdate, decodeString(want))
	return nil
}

func (p *planner) env() error {
	env := p.doc.Get("env")
	if env.Exists() && !env.IsObject() {
		return fmt.Errorf("%w: env must be an object", ErrInvalidSettings)
	}
	if !ownsTelemetry(env) {
		if own, _ := headersIn(env); len(own) > 0 && ingestEndpoint.MatchString(env.Get(endpointKey).Str) {
			if found := outOfDate(env, own, p.opts); len(found) > 0 {
				p.skip("env."+headersKey, sharedHeaders, headersKey+" holds a header of yours, so Loadline left OpenTelemetry alone, though "+
					strings.Join(found, " and ")+". The per-model view may be unavailable until you take your header out, "+
					"run loadline install with the same --config-dir flags and put it back")
			}
			return nil
		}
		if keys := strings.Join(telemetryKeys(env), ", "); keys != "" {
			p.skip("env", "telemetry is already configured by "+keys, "env already sets "+keys+
				", so Loadline left OpenTelemetry alone and the per-model view will be unavailable"+
				" unless that sends to Loadline with its current token")
			return nil
		}
	}

	if !env.Exists() {
		if err := p.doc.AppendMember("", "env", []byte("{}")); err != nil {
			return err
		}
	}
	for _, v := range telemetryEnv(p.opts.Port, p.opts.Token) {
		path := "env." + v.key
		current := p.doc.Get(path)
		literal := []byte(jsonedit.Quote(v.value))
		switch {
		case !current.Exists():
			if err := p.doc.AppendMember("env", v.key, literal); err != nil {
				return err
			}
			p.record(path, ActionAdd, v.value)
		case current.Type != gjson.String || current.Str != v.value:
			if err := p.doc.Set(path, literal); err != nil {
				return err
			}
			p.record(path, ActionUpdate, v.value)
		}
	}
	return nil
}
