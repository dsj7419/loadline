package domain

// The notification types, a Notification hook's notification_type, that say
// something about a session's state.
const (
	NotificationPermissionPrompt     = "permission_prompt"
	NotificationElicitationDialog    = "elicitation_dialog"
	NotificationElicitationURLDialog = "elicitation_url_dialog"
	NotificationAgentNeedsInput      = "agent_needs_input"
	NotificationIdlePrompt           = "idle_prompt"
	NotificationQuotaAutoResumeStale = "quota_auto_resume_stale"
)

// ToolAskUserQuestion is the tool Claude asks the user a question with.
const ToolAskUserQuestion = "AskUserQuestion"

// NotificationTypes returns the notification types Apply acts on. Claude Code
// is asked for these and no others, so a rule for a type that is missing here
// never runs. install writes them into the user's settings in this order.
func NotificationTypes() []string {
	return []string{
		NotificationPermissionPrompt,
		NotificationElicitationDialog,
		NotificationElicitationURLDialog,
		NotificationAgentNeedsInput,
		NotificationIdlePrompt,
		NotificationQuotaAutoResumeStale,
	}
}

// AskingTools returns the tools whose use means that the session waits for the
// user's answer. As with NotificationTypes, Claude Code is asked for these
// and no others, in this order.
func AskingTools() []string {
	return []string{ToolAskUserQuestion}
}

// StartsProcess reports whether h is the session's own SessionStart from a
// process that has just begun it, starting up or resuming it. Claude Code also
// fires SessionStart when a process clears or compacts its session, and goes
// on as the same process, and for a fork: that is a new session, of which no
// earlier process is known.
func (h Hook) StartsProcess() bool {
	return h.Name == "SessionStart" && h.AgentID == "" && (h.Source == "startup" || h.Source == "resume")
}

// Finished reports whether p's BgState says that the background session's work
// is over. Its process may still be there. A blocked session isn't finished:
// it needs something from the user and then goes on.
func (p Poll) Finished() bool {
	switch p.BgState {
	case "done", "stopped", "failed":
		return true
	default:
		return false
	}
}
