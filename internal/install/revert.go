package install

import (
	"fmt"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/jsonedit"
	"github.com/dsj7419/loadline/internal/wire"
)

// Revert returns settings with everything of Loadline's taken out, and the
// changes that makes:
//
//   - every hook handler that runs loadline, loadline.exe or exe with the hook
//     subcommand;
//   - the tap prefix on the status line, restoring the user's own command, or
//     the whole status line when tap printed its own;
//   - the OpenTelemetry keys, when they are Loadline's.
//
// A matcher group, event, hooks or env object that Revert empties is removed
// as well, even one the user had left empty before install. A status line
// that starts with loadline but was changed by hand is skipped, and so are the
// OpenTelemetry keys when a header of the user's stands beside Loadline's. An
// endpoint that stays is Loadline's when it leads to port, the configured one:
// on any other, it can be a collector of the user's.
// Reverting a plan gives back the bytes it was made from, except that the PowerShell
// form keeps the user's command as text, so its original escapes come back
// in the form Claude Code writes. Invalid JSON, or an object with a key
// twice, is ErrInvalidSettings.
func Revert(settings []byte, exe string, port int) ([]byte, []Change, error) {
	doc, err := parseSettings(settings)
	if err != nil {
		return nil, nil, err
	}

	r := &reverter{doc: doc, exe: exe, port: port}
	for _, step := range []func() error{r.hooks, r.statusLine, r.env} {
		if err := step(); err != nil {
			return nil, nil, err
		}
	}
	return doc.Bytes(), r.changes, nil
}

type reverter struct {
	doc     *jsonedit.Document
	exe     string
	port    int
	changes []Change
}

func (r *reverter) record(path, action, detail string) {
	r.changes = append(r.changes, Change{Path: path, Action: action, Detail: maskHeader(detail)})
}

func (r *reverter) hooks() error {
	hooks := r.doc.Get("hooks")
	if !hooks.IsObject() {
		return nil
	}

	var events []string
	hooks.ForEach(func(key, _ gjson.Result) bool {
		events = append(events, key.Str)
		return true
	})
	removed := false
	for _, event := range events {
		n, err := r.hookEvent(event)
		if err != nil {
			return err
		}
		removed = removed || n > 0
	}
	if removed && r.doc.IsEmpty("hooks") {
		return r.doc.RemoveMember("", "hooks")
	}
	return nil
}

// hookEvent removes Loadline's handlers from one event, with what that empties,
// and returns how many it removed.
func (r *reverter) hookEvent(event string) (int, error) {
	path := "hooks." + gjson.Escape(event)
	groups := jsonedit.Elements(r.doc.Get(path))
	removed := 0
	for gi := len(groups) - 1; gi >= 0; gi-- {
		handlers := jsonedit.Elements(groups[gi].Get("hooks"))
		var own []int
		for hi, handler := range handlers {
			if isOwnHandler(handler, r.exe) {
				own = append(own, hi)
			}
		}
		if len(own) == 0 {
			continue
		}

		if len(own) == len(handlers) {
			if err := r.doc.RemoveElement(path, gi); err != nil {
				return 0, err
			}
		} else {
			for i := len(own) - 1; i >= 0; i-- {
				if err := r.doc.RemoveElement(fmt.Sprintf("%s.%d.hooks", path, gi), own[i]); err != nil {
					return 0, err
				}
			}
		}
		for _, hi := range own {
			r.record("hooks."+event, ActionRemove, handlers[hi].Get("command").Str+" "+hookArg)
		}
		removed += len(own)
	}

	if removed > 0 && r.doc.IsEmpty(path) {
		if err := r.doc.RemoveMember("hooks", event); err != nil {
			return 0, err
		}
	}
	return removed, nil
}

func (r *reverter) statusLine() error {
	line := r.doc.Get("statusLine")
	command := line.Get("command")
	if !line.IsObject() || command.Type != gjson.String {
		return nil
	}
	tap, match := parseTapCommand(command.Raw, r.exe)
	switch match {
	case foreign:
		return nil
	case edited:
		r.record("statusLine.command", ActionSkip,
			"it starts with loadline but was changed by hand; remove the loadline part yourself")
		return nil
	case tapped:
	}

	if tap.print {
		if err := r.doc.RemoveMember("", "statusLine"); err != nil {
			return err
		}
		r.record("statusLine", ActionRemove, command.Str)
		return nil
	}
	original := tap.originalLiteral()
	if err := r.doc.Set("statusLine.command", []byte(original)); err != nil {
		return err
	}
	r.record("statusLine.command", ActionUpdate, decodeString(original))
	return nil
}

func (r *reverter) env() error {
	env := r.doc.Get("env")
	if !ownsTelemetry(env) {
		if own, _ := headersIn(env); len(own) > 0 {
			r.record("env."+headersKey, ActionSkip, sharedHeaders+"; take out yourself what sends to Loadline")
		}
		if env.Get(endpointKey).Str == wire.BaseURL(r.port)+wire.LogsPath {
			r.record("env."+endpointKey, ActionSkip, "it leads to Loadline; take it out yourself")
		}
		return nil
	}

	for _, v := range telemetryEnv(0, "") {
		current := r.doc.Get("env." + v.key)
		if !current.Exists() {
			continue
		}
		if err := r.doc.RemoveMember("env", v.key); err != nil {
			return err
		}
		r.record("env."+v.key, ActionRemove, gjson.ParseBytes(MaskToken([]byte(current.Raw))).String())
	}
	if r.doc.IsEmpty("env") {
		return r.doc.RemoveMember("", "env")
	}
	return nil
}
