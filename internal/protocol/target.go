package protocol

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// ellipsis stands in a target for the part of a path, or the arguments of
	// a command, that was left behind.
	ellipsis = "\u2026"
	// maxTargetRunes caps a short target. Longer, it is not short, and it is
	// dropped whole rather than cut.
	maxTargetRunes = 128
	// maxSegmentRunes caps a file-path segment before it is cut to its first
	// maxSegmentRunes-1 runes and an ellipsis.
	maxSegmentRunes = 48
)

// ToolInput is the part of a hook's tool_input a short target is worked out
// from: a file tool's path, a command and a URL. Every other member — the
// file's content, the command's arguments and a question's text among them —
// is read past in the hook process and never kept.
type ToolInput struct {
	FilePath     string `json:"file_path"`
	NotebookPath string `json:"notebook_path"`
	Path         string `json:"path"`
	Command      string `json:"command"`
	URL          string `json:"url"`
}

// ToolTarget is the short form of what a tool's use is about: for a file tool,
// the file's name and the folder it is in; for a command, the program's name
// alone; for WebFetch, the web address's host. It is a pure function of the
// tool and its input, and it never holds file contents, command arguments or
// assignments, a URL's user, path or query, or a question's text. Every tool
// not named here — AskUserQuestion, WebSearch and the MCP tools among them —
// has no target. The result is always empty or a valid short target.
func ToolTarget(tool string, in ToolInput) string {
	var target string
	switch tool {
	case "Read", "Edit", "MultiEdit", "Write":
		target = fileTarget(in.FilePath)
	case "NotebookEdit":
		target = fileTarget(in.NotebookPath)
	case "Glob", "Grep":
		target = fileTarget(in.Path)
	case "Bash":
		target = commandTarget(bashProgram, in.Command)
	case "PowerShell":
		target = commandTarget(powershellProgram, in.Command)
	case "WebFetch":
		target = webTarget(in.URL)
	default:
		return ""
	}
	if !validTarget(target) {
		return ""
	}
	return target
}

// validTarget reports whether s is a short target Loadline will keep: valid
// UTF-8, at most maxTargetRunes runes, and free of any control (Unicode Cc) or
// format (Cf) character, which could hide or reorder what the target reads as.
func validTarget(s string) bool {
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > maxTargetRunes {
		return false
	}
	for _, r := range s {
		if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

// fileTarget is the short form of a file path: its last two segments, joined
// by the separator before the last one (/ if there is none), with an ellipsis
// and that separator in front when anything — an earlier segment, a root or a
// drive — came before them.
func fileTarget(path string) string {
	segments, separators := splitPath(path)
	if len(segments) == 0 {
		return ""
	}
	first := len(segments) - 2
	if first < 0 {
		first = 0
	}
	separator := "/"
	if before := separators[len(separators)-1]; before != 0 {
		separator = string(before)
	}
	kept := make([]string, 0, 2)
	for _, segment := range segments[first:] {
		kept = append(kept, cutSegment(segment))
	}
	joined := strings.Join(kept, separator)
	// Something came before the kept segments when earlier ones remain, or a
	// separator — a root or a drive's — leads the first kept one.
	if first > 0 || separators[first] != 0 {
		return ellipsis + separator + joined
	}
	return joined
}

// splitPath breaks path on / and \, dropping empty segments, and returns each
// segment with the separator byte that came just before it, or 0 for a
// segment at the start with no separator in front of it.
func splitPath(path string) (segments []string, separators []byte) {
	for i := 0; i < len(path); {
		var separator byte
		for i < len(path) && (path[i] == '/' || path[i] == '\\') {
			separator = path[i]
			i++
		}
		if i >= len(path) {
			break
		}
		start := i
		for i < len(path) && path[i] != '/' && path[i] != '\\' {
			i++
		}
		segments = append(segments, path[start:i])
		separators = append(separators, separator)
	}
	return segments, separators
}

// cutSegment returns segment unchanged, or its first maxSegmentRunes-1 runes
// and an ellipsis when it holds more than maxSegmentRunes.
func cutSegment(segment string) string {
	if utf8.RuneCountInString(segment) <= maxSegmentRunes {
		return segment
	}
	runes := 0
	for i := range segment {
		if runes == maxSegmentRunes-1 {
			return segment[:i] + ellipsis
		}
		runes++
	}
	return segment
}

// A command's first word must be a program as a whole: its name, or a path to
// it. Each pattern captures the name, and matches nothing when the word could
// be data. PowerShell reads a quoted word as a value unless & or . stands
// before it, and a word that begins with a digit or an operator as an
// expression.
const (
	space       = `[ \t\r\n]`
	assignments = `(?:[A-Za-z_][A-Za-z0-9_]*=[A-Za-z0-9_./:@%+,-]*` + space + `+)*`

	root          = `(?:~[/\\]|[A-Za-z]:[/\\])?`
	folders       = `(?:[A-Za-z0-9_.+-]*[/\\])*`
	quotedFolders = `(?:[A-Za-z0-9_.+ ()-]*[/\\])*`
	name          = `([A-Za-z0-9][A-Za-z0-9_.+-]{0,31})`
	program       = `(?:` + root + folders + name + `|"` + root + quotedFolders + name + `"|'` + root + quotedFolders + name + `')`

	bareFolders = `(?:(?:~|[A-Za-z]:|\.*(?:[A-Za-z][A-Za-z0-9_.+-]*)?)[/\\]` + folders + `)?`
	bareName    = `([A-Za-z][A-Za-z0-9_.+-]{0,31})`

	wordEnd = `(?:` + space + `|$)`
)

var (
	bashProgram       = regexp.MustCompile(`^` + space + `*` + assignments + `(?:\.` + space + `+)?` + program + wordEnd)
	powershellProgram = regexp.MustCompile(`^` + space + `*(?:[&.]` + space + `+` + program + `|` + bareFolders + bareName + `)` + wordEnd)
)

// commandTarget is the name of the program that command runs, as pattern finds
// it, with an ellipsis for any arguments that follow.
func commandTarget(pattern *regexp.Regexp, command string) string {
	match := pattern.FindStringSubmatch(command)
	if match == nil {
		return ""
	}
	// The name is in the one group that took part in the match.
	target := strings.Join(match[1:], "")
	if strings.Trim(command[len(match[0]):], " \t\r\n") != "" {
		target += " " + ellipsis
	}
	return target
}

// hostChars is the whole of a kept host: ASCII letters, digits, dot, hyphen,
// underscore, or colon for IPv6. A zone or another script gives no target.
var hostChars = regexp.MustCompile(`^[A-Za-z0-9._:-]+$`)

// webTarget is the host of an http or https URL alone — no user, port, path or
// query — and empty for any other scheme or a host of other characters.
func webTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	host := u.Hostname()
	if !hostChars.MatchString(host) {
		return ""
	}
	return host
}

// emptyLongFields empties each kept member that a payload would encode in more
// than maxHookField bytes, so a member that long gives no target, as a
// HookInput field that long is emptied.
func (in *ToolInput) emptyLongFields() {
	for _, field := range []*string{&in.FilePath, &in.NotebookPath, &in.Path, &in.Command, &in.URL} {
		if !fitsInAField(*field) {
			*field = ""
		}
	}
}
