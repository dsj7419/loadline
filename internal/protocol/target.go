package protocol

import (
	"net/url"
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
	// maxProgramRunes caps a command's program name, which is never cut to
	// fit: a longer one gives no target.
	maxProgramRunes = 32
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
		target = commandTarget(in.Command, false)
	case "PowerShell":
		target = commandTarget(in.Command, true)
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

// commandTarget is the short form of a command: its program's name alone,
// with an ellipsis for whatever followed. It skips leading white space, a
// call or dot-source operator (& or .) as a whole word, and leading NAME=value
// assignments whose value holds only the safe characters. An assignment whose
// value holds anything else gives no target, so a quoted secret never leaks.
//
// The two shells read the first word differently, so powershell says which is
// in hand. In Bash a quoted first word is the command. In PowerShell a quoted
// first word is a value, not a program, unless a call (&) or dot-source (.)
// operator came before it; and without such an operator the program's name
// must begin with a letter, which keeps a number or an operator such as -join
// from being read as a program and its text leaking.
func commandTarget(command string, powershell bool) string {
	s := command
	called := false
	for {
		s = strings.TrimLeft(s, " \t\n\r")
		if s == "" {
			return ""
		}
		if (s[0] == '&' || s[0] == '.') && (len(s) == 1 || isSpace(s[1])) {
			called, s = true, s[1:]
			continue
		}
		rest, isAssignment, unsafe := leadingAssignment(s)
		if !isAssignment {
			break
		}
		if unsafe {
			return ""
		}
		s = rest
	}

	quoted := s[0] == '"' || s[0] == '\''
	word, rest, ok := programWord(s)
	if !ok {
		return ""
	}
	// A quoted word at the start of a PowerShell command is a value; only a
	// call or dot-source operator makes it a program.
	if powershell && quoted && !called {
		return ""
	}
	program := lastPathElement(word)
	if !validProgram(program) {
		return ""
	}
	// Without a call operator, a PowerShell program's name begins with a
	// letter; a number or an operator is not a program whose name may be kept.
	if powershell && !called && !isLetter(program[0]) {
		return ""
	}
	if strings.TrimLeft(rest, " \t\n\r") != "" {
		return program + " " + ellipsis
	}
	return program
}

func isLetter(b byte) bool { return ('A' <= b && b <= 'Z') || ('a' <= b && b <= 'z') }

// leadingAssignment reads a leading NAME=value word. isAssignment is true when
// s begins with NAME=, NAME being [A-Za-z_][A-Za-z0-9_]*. unsafe is true when
// the value, read to the next white space, holds a character outside the safe
// set, so the command gives no target. rest is what follows a safe assignment.
func leadingAssignment(s string) (rest string, isAssignment, unsafe bool) {
	i := 0
	if i >= len(s) || !isNameStart(s[i]) {
		return s, false, false
	}
	for i < len(s) && isNameByte(s[i]) {
		i++
	}
	if i >= len(s) || s[i] != '=' {
		return s, false, false
	}
	i++
	value := i
	for i < len(s) && !isSpace(s[i]) {
		i++
	}
	if !safeAssignmentValue(s[value:i]) {
		return s, true, true
	}
	return s[i:], true, false
}

// programWord reads the program at the start of s: up to white space, or, when
// it opens with a quote, up to the matching quote. ok is false when a quote
// has no match. rest is what follows the program word.
func programWord(s string) (word, rest string, ok bool) {
	if s == "" {
		return "", "", false
	}
	if s[0] == '"' || s[0] == '\'' {
		end := strings.IndexByte(s[1:], s[0])
		if end < 0 {
			return "", "", false
		}
		return s[1 : 1+end], s[2+end:], true
	}
	if end := strings.IndexAny(s, " \t\n\r"); end >= 0 {
		return s[:end], s[end:], true
	}
	return s, "", true
}

// lastPathElement keeps what follows the last / or \ of s.
func lastPathElement(s string) string {
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		return s[i+1:]
	}
	return s
}

// validProgram reports whether program is 1 to maxProgramRunes of the
// characters a program name may hold, and so may be kept as one. The set is
// ASCII, so its length in bytes is its length in runes.
func validProgram(program string) bool {
	if len(program) < 1 || len(program) > maxProgramRunes {
		return false
	}
	for i := 0; i < len(program); i++ {
		if !isProgramByte(program[i]) {
			return false
		}
	}
	return true
}

// webTarget is the host of an http or https URL, without its user, password,
// port, path or query. A URL of any other scheme, or one that will not parse,
// gives no target.
func webTarget(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.Hostname()
}

func isNameStart(b byte) bool {
	return b == '_' || ('A' <= b && b <= 'Z') || ('a' <= b && b <= 'z')
}

func isNameByte(b byte) bool { return isNameStart(b) || ('0' <= b && b <= '9') }

// safeAssignmentValue reports whether value holds only the characters a
// leading assignment's value may, and so says nothing that needs hiding.
func safeAssignmentValue(value string) bool {
	for i := 0; i < len(value); i++ {
		b := value[i]
		switch {
		case 'A' <= b && b <= 'Z', 'a' <= b && b <= 'z', '0' <= b && b <= '9':
		case strings.IndexByte("_./:@%+,-", b) >= 0:
		default:
			return false
		}
	}
	return true
}

func isProgramByte(b byte) bool {
	switch {
	case 'A' <= b && b <= 'Z', 'a' <= b && b <= 'z', '0' <= b && b <= '9':
		return true
	default:
		return strings.IndexByte("_.+-", b) >= 0
	}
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
