package protocol

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/dsj7419/loadline/internal/domain"
)

// HookInput is the part of a hook's JSON input that Loadline keeps. It is the
// privacy boundary for hooks: decoding into it drops every other field, among
// them the prompt, tool input and output, and messages, before anything is
// posted or spooled. Do not add a field without deciding that it can never
// carry content.
//
// ToolTarget is the one exception, and the reason the two readers below
// differ: it is not a field Claude Code sends but the short target
// ReadClaudeHookInput works out from tool_input in the hook process, after
// which the rest of the input is dropped. The server's ReadHookInput keeps a
// ToolTarget only when validTarget holds, so a forged or oversized one is
// dropped.
type HookInput struct {
	SessionID        string `json:"session_id,omitempty"`
	HookEventName    string `json:"hook_event_name,omitempty"`
	Source           string `json:"source,omitempty"`
	Reason           string `json:"reason,omitempty"`
	NotificationType string `json:"notification_type,omitempty"`
	ToolName         string `json:"tool_name,omitempty"`
	AgentID          string `json:"agent_id,omitempty"`
	AgentType        string `json:"agent_type,omitempty"`
	PermissionMode   string `json:"permission_mode,omitempty"`
	Cwd              string `json:"cwd,omitempty"`
	// ToolTarget is the short target of a permission prompt (see ToolTarget).
	// Only ReadClaudeHookInput sets it, and only for a permission request.
	ToolTarget string `json:"tool_target,omitempty"`
}

// permissionRequestEvent is the hook_event_name of a permission prompt, the
// one event a short target is derived and forwarded for.
const permissionRequestEvent = "PermissionRequest"

// ReadHookInput decodes the JSON object at the start of r into a HookInput,
// as encoding/json would, in memory that does not grow with the input. A
// hook's input can run to many megabytes of tool output, which a JSON
// decoder would hold whole, so the object is read as a stream instead: it
// holds a 16 KiB read buffer, the nesting of the value being read, at most
// 10 000 levels, and the members it keeps, at most MaxPayloadBytes each and
// 1 MiB in all. A longer member is checked and passed over unkept; as it
// could not be forwarded anyway, its field reads as empty. So does a field
// that a payload would encode in more than 4 KiB, which keeps every payload
// encoded from a HookInput within MaxPayloadBytes. As in encoding/json, the
// last occurrence of a key, in any letter case, wins.
//
// Every field is optional, and one holding a value of the wrong type is
// left empty. Input that encoding/json would refuse, in a kept member or a
// passed-over one, is an error, and then nothing is returned. Decoding stops
// at the object's closing brace, though up to 16 KiB past it may have been
// read from r into the buffer.
func ReadHookInput(r io.Reader) (HookInput, error) {
	kept, err := shortMembers(bufio.NewReaderSize(r, hookReadBuffer), nil)
	if err != nil {
		return HookInput{}, fmt.Errorf("decode hook input: %w", err)
	}
	var in HookInput
	if err := ignoreFieldTypeError(json.Unmarshal(kept, &in)); err != nil {
		return HookInput{}, fmt.Errorf("decode hook input: %w", err)
	}
	in.emptyLongFields()
	// The hook sends a target only for a permission request, and the server
	// keeps it in memory only and there alone, re-checking it: a target on any
	// other event, or one that is not a valid short target, was forged or
	// spooled by another version, and is dropped.
	if in.HookEventName != permissionRequestEvent || !validTarget(in.ToolTarget) {
		in.ToolTarget = ""
	}
	return in, nil
}

// ReadClaudeHookInput is the hook process's reader. It decodes the hook's JSON
// input as ReadHookInput does, and on top of that works out the short target
// (ToolTarget) from tool_input before dropping the tool's input. The
// HookInput it returns, encoded, never holds tool_input: the input leaves the
// hook process as, at most, the short target, and only for a permission
// request the dashboard will show — the session's own, not a subagent's, which
// it never surfaces. Any tool_target Claude Code itself sends is ignored; the
// hook derives its own.
func ReadClaudeHookInput(r io.Reader) (HookInput, error) {
	var tin ToolInput
	kept, err := shortMembers(bufio.NewReaderSize(r, hookReadBuffer), &tin)
	if err != nil {
		return HookInput{}, fmt.Errorf("decode hook input: %w", err)
	}
	var in HookInput
	if err := ignoreFieldTypeError(json.Unmarshal(kept, &in)); err != nil {
		return HookInput{}, fmt.Errorf("decode hook input: %w", err)
	}
	in.emptyLongFields()
	in.ToolTarget = ""
	if in.HookEventName == permissionRequestEvent && in.AgentID == "" {
		in.ToolTarget = ToolTarget(in.ToolName, tin)
	}
	return in, nil
}

// maxHookField is the longest a HookInput field may be as a payload encodes
// it, quotes aside. All ten fields that long, with their names, come to
// about 40 KiB, so no hook event is refused, or spooled for good, for its
// size.
const maxHookField = 4 << 10

// emptyLongFields empties each field longer than maxHookField as a payload
// encodes it, as if it were a member too long to keep.
func (in *HookInput) emptyLongFields() {
	for _, field := range []*string{
		&in.SessionID, &in.HookEventName, &in.Source, &in.Reason, &in.NotificationType,
		&in.ToolName, &in.AgentID, &in.AgentType, &in.PermissionMode, &in.Cwd, &in.ToolTarget,
	} {
		if !fitsInAField(*field) {
			*field = ""
		}
	}
}

// fitsInAField reports whether json.Marshal writes s in at most maxHookField
// bytes, quotes aside. Escaping writes a byte as six at most, so a short
// string needs no encoding to tell.
func fitsInAField(s string) bool {
	if 6*len(s) <= maxHookField {
		return true
	}
	encoded, err := json.Marshal(s)
	return err == nil && len(encoded)-2 <= maxHookField
}

// HookEvent maps a hook payload to the domain event, stamped with the
// envelope's time, config dir and process ID.
func HookEvent(env Envelope, in HookInput) (domain.Hook, error) {
	if in.SessionID == "" {
		return domain.Hook{}, errors.New("hook input has no session_id")
	}
	return domain.Hook{
		At:               env.At,
		Dir:              domain.ConfigDir(env.ConfigDir),
		Session:          domain.SessionID(in.SessionID),
		PID:              env.PID,
		Name:             in.HookEventName,
		Source:           in.Source,
		Reason:           in.Reason,
		NotificationType: in.NotificationType,
		ToolName:         in.ToolName,
		ToolTarget:       in.ToolTarget,
		AgentID:          in.AgentID,
	}, nil
}
