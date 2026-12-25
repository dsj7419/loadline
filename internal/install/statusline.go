package install

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/tidwall/gjson"

	"github.com/dsj7419/loadline/internal/jsonedit"
)

// The status-line commands install writes. The user's own command stays in
// the settings file behind the tap prefix, so anything else that reads the
// same file gets the same status line.
//
//	bash, a plain command: "<exe>" tap | <original>
//	bash, anything else:   "<exe>" tap | ( ( <original>
//	                       ) )
//	PowerShell:            & "<exe>" tap --run-b64 '<original as unpadded base64url>'
//	no status line of the user's own: "<exe>" tap --print, after & in PowerShell
//
// The subshells keep the meaning of a list, a script of several lines or a
// command that starts with a reserved word: the pipe feeds all of it, as the
// status-line JSON fed all of the original. A group would too, but bash 3.2,
// macOS's /bin/bash and /bin/sh, runs an EXIT trap set inside a group that is
// part of a pipeline only when the shell exits from inside the group, through
// exit or set -e. The inner subshell has no pipe of its own, so a command in
// it run in the background reads /dev/null, as it does in the original on its
// own; bash 4.4 and later give it the pipe instead within the outer one. The
// closing parentheses go on a line of their own so a trailing comment cannot
// swallow them; an original that the wrap would still break is left alone.
// What no wrap keeps is a parse-time option a script turns on for its own
// later lines, such as shopt -s extglob or expand_aliases: bash parses the
// whole wrap before it runs any of it, so such a script belongs in a file of
// its own. PowerShell gets the original out of band, because it would
// re-encode JSON piped between commands and its quoting of native arguments
// differs between versions; tap decodes the original and runs it.
const (
	// maxPowerShellCommand bounds the PowerShell form, in UTF-16 code units:
	// parts of Windows cut a command line at 8191 characters.
	maxPowerShellCommand = 8000

	powerShellCall = "& "
	tapPipe        = " tap | "
	// Spaced, because (( would start arithmetic in bash and zsh.
	wrapOpen    = "( ( "
	wrapClose   = "\n) )"
	runB64Open  = " tap --run-b64 '"
	runB64Close = "'"
	printSuffix = " tap --print"
)

// wraps are the ways a bash form can enclose an original that is not a plain
// command: install's own, then the group earlier builds wrote, which
// uninstall still restores and install replaces.
var wraps = [...]struct{ open, close string }{
	{wrapOpen, wrapClose},
	{"{ ", "\n}"},
}

// reservedWords start a compound command. After a pipe, some of them, such
// as time and !, mean something else or nothing at all.
var reservedWords = []string{"time", "!", "if", "for", "while", "until", "case", "select", "function", "coproc", "{", "[["}

// tapCommand is a status-line command that runs through loadline tap.
type tapCommand struct {
	// print means tap prints a status line of its own because the user had
	// none.
	print bool
	// original is the user's own command.
	original []char
}

// char is one character of a JSON string literal together with the bytes
// that encode it there. Moving a user's command in and out of the bash forms
// character by character keeps whatever escapes the file used, so reverting
// restores the original bytes.
type char struct {
	raw string
	r   rune
}

// tapMatch says how a status-line command relates to Loadline.
type tapMatch uint8

const (
	// foreign commands do not start with Loadline.
	foreign tapMatch = iota
	// tapped commands are in one of the forms install writes.
	tapped
	// edited commands start with Loadline but in no form install writes,
	// most likely because one was changed by hand. Loadline leaves them
	// alone rather than guess.
	edited
)

// literal returns the command for shell as a JSON string literal; a blank
// original gets the print form, never an empty wrap. When the command
// cannot be built it returns instead why, as a phrase that follows
// "statusLine.command".
func (t tapCommand) literal(exe string, shell Shell) (string, string) {
	launcher := `"` + exe + `"`
	if shell == ShellPowerShell {
		launcher = powerShellCall + launcher
	}
	original := text(t.original)

	var body string
	switch {
	case t.print || strings.TrimSpace(original) == "":
		body = jsonedit.Escape(launcher + printSuffix)
	case hasNoCommand(original):
		// Only an earlier build wrapped such an original: a wrap of nothing
		// but comments does not parse, and the print form would lose the
		// user's lines, so it stays as it is for uninstall to restore.
		return "", "holds only comments, which Loadline no longer wraps; uninstall restores them"
	case shell == ShellPowerShell:
		command := launcher + runB64Open + base64.RawURLEncoding.EncodeToString([]byte(original)) + runB64Close
		if utf16Len(command) > maxPowerShellCommand {
			return "", fmt.Sprintf("would be longer than the %d characters a Windows command line safely holds "+
				"once wrapped for PowerShell", maxPowerShellCommand)
		}
		body = jsonedit.Escape(command)
	case isPlainCommand(original):
		body = jsonedit.Escape(launcher+tapPipe) + raw(t.original)
	case strings.HasSuffix(original, `\`):
		// Escaped or not: on Windows the command line that reaches Git Bash
		// may have one backslash where the file has two.
		return "", "ends in a backslash, which can join it to the line Loadline adds after it"
	case holdsHereDocument(original):
		return "", "holds a here-document, which would take the line Loadline adds after it as its own " +
			"unless it is terminated"
	default:
		body = jsonedit.Escape(launcher+tapPipe+wrapOpen) + raw(t.original) + jsonedit.Escape(wrapClose)
	}
	return `"` + body + `"`, ""
}

// hasNoCommand reports whether every line of command is blank or a comment,
// in bash and PowerShell alike.
func hasNoCommand(command string) bool {
	for line := range strings.SplitSeq(command, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return false
		}
	}
	return true
}

// holdsHereDocument reports whether command uses the here-document operator
// << or <<-, as opposed to the here-string <<<. It errs towards yes: a << in
// quotes counts too.
func holdsHereDocument(command string) bool {
	for i := strings.Index(command, "<<"); i >= 0; i = strings.Index(command, "<<") {
		if !strings.HasPrefix(command[i:], "<<<") {
			return true
		}
		command = command[i+3:]
	}
	return false
}

// originalLiteral returns the user's own command as a JSON string literal:
// the bytes it had before install, in the bash forms.
func (t tapCommand) originalLiteral() string {
	return `"` + raw(t.original) + `"`
}

// isPlainCommand reports whether original can follow the pipe as it is: it
// holds no character the shell treats specially and does not start with a
// reserved word, so the pipe feeds all of it.
func isPlainCommand(original string) bool {
	trimmed := strings.TrimSpace(original)
	if trimmed == "" || strings.ContainsFunc(trimmed, func(r rune) bool { return !isPlainRune(r) }) {
		return false
	}
	first, _, _ := strings.Cut(trimmed, " ")
	return !slices.Contains(reservedWords, first)
}

func isPlainRune(r rune) bool {
	switch {
	case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9':
		return true
	default:
		return strings.ContainsRune(` _./~:=+@%,-'"`, r)
	}
}

// parseTapCommand tells whether a status-line command, given as its JSON
// string literal, is one install wrote, for any Loadline path or exe, and if
// so recovers the user's own command. Install writes PowerShell's call
// operator and one space, or nothing, ahead of the program, and its path in
// ASCII double quotes. A command that starts with Loadline in any other way
// counts as edited: behind whitespace or an operator spaced otherwise, or
// with the path bare, in other quotes or in guillemets, wherever cutLauncher
// or otherReadings finds it.
func parseTapCommand(literal, exe string) (tapCommand, tapMatch) {
	chars := splitString(literal)
	launcher := trimLeadingSpace(chars)
	if afterCall, called := cutText(launcher, "&"); called {
		launcher = trimLeadingSpace(afterCall)
	}
	path, rest, quote := cutLauncher(launcher)
	if !isLoadlinePath(text(path), exe) {
		if slices.ContainsFunc(otherReadings(launcher), func(p string) bool { return isLoadlinePath(p, exe) }) {
			return tapCommand{}, edited
		}
		return tapCommand{}, foreign
	}
	lead := text(chars[:len(chars)-len(launcher)])
	if quote != straightDouble || lead != "" && lead != powerShellCall {
		return tapCommand{}, edited
	}
	if text(rest) == printSuffix {
		return tapCommand{print: true}, tapped
	}
	if lead == powerShellCall {
		return parseRunB64(rest)
	}
	return parsePipe(rest)
}

// UsesPowerShellWrapper reports whether the status line in settings is the
// PowerShell form install writes around a user's own command, for which tap
// starts PowerShell to run that command on every refresh. Settings that are
// not valid JSON report false.
func UsesPowerShellWrapper(settings []byte, exe string) bool {
	body := bytes.TrimPrefix(settings, []byte(jsonedit.UTF8BOM))
	if !gjson.ValidBytes(body) {
		return false
	}
	command := gjson.GetBytes(body, "statusLine.command")
	if command.Type != gjson.String || !strings.HasPrefix(command.Str, powerShellCall) {
		return false
	}
	// Behind the PowerShell call, only the wrapper and the print form are
	// install's.
	tap, match := parseTapCommand(command.Raw, exe)
	return match == tapped && !tap.print
}

// quoteKind is how a status-line command quotes the program it starts with.
type quoteKind uint8

const (
	// unquoted programs end at the first blank.
	unquoted quoteKind = iota
	// straightDouble is the ASCII double quote ", the only quote install
	// writes.
	straightDouble
	// otherDouble is a typographic double quote: “, ” or „.
	otherDouble
	// single is a single quote, ASCII or typographic: ', ‘, ’, ‚ or ‛.
	single
)

// cutLauncher splits off the program a command starts with: a quoted path,
// or else its first word. A path in ASCII double quotes, as install writes
// it, ends at the next one, as bash reads it. A path in any other quote,
// ASCII single or typographic, ends where PowerShell ends it: PowerShell is
// the one shell that takes typographic quotes for quotes, and a hand edit or
// a word processor can leave them. A path whose closing quote is missing is
// no path at all.
func cutLauncher(chars []char) (path, rest []char, quote quoteKind) {
	if len(chars) == 0 {
		return nil, nil, unquoted
	}
	opening, after := chars[0].r, chars[1:]
	switch {
	case opening == '"':
		path, rest = cutBashString(after, '"')
		return path, rest, straightDouble
	case isDoubleQuote(opening):
		path, rest = cutPowerShellString(after, isDoubleQuote)
		return path, rest, otherDouble
	case isSingleQuote(opening):
		path, rest = cutPowerShellString(after, isSingleQuote)
		return path, rest, single
	}
	path, rest = cutWord(chars)
	return path, rest, unquoted
}

// otherReadings returns the programs a command that starts with a quote or a
// guillemet names in the readings cutLauncher does not take, each of which a
// hand edit can leave: its first word, quotes and all, which still ends in
// the program's name when the quotes cover only part of the path or one is
// left open; bash's reading of a path in ASCII single quotes, which ends at
// the next one; PowerShell's of a path in ASCII double quotes, which ends at
// the next double quote of any kind; and a path in guillemets, which no shell
// reads as quotes but a word processor can put in their place. None of them
// is a form install writes.
func otherReadings(chars []char) []string {
	if path, ok := inGuillemets(chars); ok {
		return []string{path}
	}
	if len(chars) == 0 || !isDoubleQuote(chars[0].r) && !isSingleQuote(chars[0].r) {
		return nil
	}
	word, _ := cutWord(chars)
	readings := []string{text(word)}
	switch opening, after := chars[0].r, chars[1:]; opening {
	case '\'':
		path, _ := cutBashString(after, '\'')
		readings = append(readings, text(path))
	case '"':
		path, _ := cutPowerShellString(after, isDoubleQuote)
		readings = append(readings, text(path))
	}
	return readings
}

// inGuillemets returns what stands between the guillemet chars start with and
// the first that closes it, without the spaces French sets inside the two, and
// whether chars start with such a pair.
func inGuillemets(chars []char) (content string, found bool) {
	if len(chars) == 0 {
		return "", false
	}
	opening, after := chars[0].r, chars[1:]
	end := slices.IndexFunc(after, func(c char) bool { return isGuillemetPair(opening, c.r) })
	if end < 0 {
		return "", false
	}
	return strings.TrimSpace(text(after[:end])), true
}

// cutWord splits chars at the first blank.
func cutWord(chars []char) (word, rest []char) {
	end := slices.IndexFunc(chars, func(c char) bool { return c.r == ' ' || c.r == '\t' })
	if end < 0 {
		end = len(chars)
	}
	return chars[:end], chars[end:]
}

// cutBashString splits chars, which follow a string's opening quote, at the
// next quote, as bash reads a string in single quotes, or one in double
// quotes that holds no escape. It returns nothing when no quote closes the
// string.
func cutBashString(chars []char, quote rune) (content, rest []char) {
	end := slices.IndexFunc(chars, func(c char) bool { return c.r == quote })
	if end < 0 {
		return nil, nil
	}
	return chars[:end], chars[end+1:]
}

// cutPowerShellString splits chars, which follow a string's opening quote,
// at its closing quote, as PowerShell reads a string: any quote isQuote
// accepts closes it, whichever opened it, except that two together stand for
// the second of them. It returns nothing when no quote closes the string.
func cutPowerShellString(chars []char, isQuote func(rune) bool) (content, rest []char) {
	for len(chars) > 0 {
		c := chars[0]
		chars = chars[1:]
		if isQuote(c.r) {
			if len(chars) == 0 || !isQuote(chars[0].r) {
				return content, chars
			}
			c, chars = chars[0], chars[1:]
		}
		content = append(content, c)
	}
	return nil, nil
}

// isDoubleQuote reports whether PowerShell reads r as a double quote.
func isDoubleQuote(r rune) bool { return strings.ContainsRune(`"“”„`, r) }

// isSingleQuote reports whether PowerShell reads r as a single quote.
func isSingleQuote(r rune) bool { return strings.ContainsRune(`'‘’‚‛`, r) }

// isGuillemetPair reports whether opening and closing are a pair of
// guillemets, pointing out («…») or in (»…«). No shell reads either as a
// quote.
func isGuillemetPair(opening, closing rune) bool {
	return opening == '«' && closing == '»' || opening == '»' && closing == '«'
}

func parsePipe(rest []char) (tapCommand, tapMatch) {
	after, ok := cutText(rest, tapPipe)
	if !ok {
		return tapCommand{}, edited
	}
	// No plain command starts like a wrap: each opening holds a character a
	// plain command cannot.
	for _, wrap := range wraps {
		inner, opened := cutText(after, wrap.open)
		if !opened {
			continue
		}
		original, closed := cutSuffix(inner, wrap.close)
		if !closed {
			return tapCommand{}, edited
		}
		return tappedOriginal(original)
	}
	return tappedOriginal(after)
}

// tappedOriginal is a tapped command with the user's own original. Nothing
// but blanks behind the prefix means there was no status line of the user's
// own, so tap prints its own. Comments are the user's own lines, which an
// earlier build wrapped, so they are kept for uninstall to restore.
func tappedOriginal(original []char) (tapCommand, tapMatch) {
	if strings.TrimSpace(text(original)) == "" {
		return tapCommand{print: true}, tapped
	}
	return tapCommand{original: original}, tapped
}

func parseRunB64(rest []char) (tapCommand, tapMatch) {
	after, ok := cutText(rest, runB64Open)
	if !ok {
		return tapCommand{}, edited
	}
	encoded, closed := cutSuffix(after, runB64Close)
	if !closed {
		return tapCommand{}, edited
	}
	decoded, err := base64.RawURLEncoding.DecodeString(text(encoded))
	// Only the encoding install writes counts: no padding, no line breaks.
	if err != nil || !utf8.Valid(decoded) || base64.RawURLEncoding.EncodeToString(decoded) != text(encoded) {
		return tapCommand{}, edited
	}
	return tappedOriginal(splitString(jsonedit.Quote(string(decoded))))
}

// cutText reports whether chars start with prefix, and returns the rest.
func cutText(chars []char, prefix string) ([]char, bool) {
	i := 0
	for _, r := range prefix {
		if i == len(chars) || chars[i].r != r {
			return nil, false
		}
		i++
	}
	return chars[i:], true
}

// trimLeadingSpace returns chars without the whitespace they start with.
func trimLeadingSpace(chars []char) []char {
	start := slices.IndexFunc(chars, func(c char) bool { return !unicode.IsSpace(c.r) })
	if start < 0 {
		return nil
	}
	return chars[start:]
}

// cutSuffix reports whether chars end with suffix, and returns what precedes
// it.
func cutSuffix(chars []char, suffix string) ([]char, bool) {
	runes := []rune(suffix)
	if len(chars) < len(runes) {
		return nil, false
	}
	start := len(chars) - len(runes)
	for i, r := range runes {
		if chars[start+i].r != r {
			return nil, false
		}
	}
	return chars[:start], true
}

func text(chars []char) string {
	var b strings.Builder
	for _, c := range chars {
		b.WriteRune(c.r)
	}
	return b.String()
}

func raw(chars []char) string {
	var b strings.Builder
	for _, c := range chars {
		b.WriteString(c.raw)
	}
	return b.String()
}

// splitString splits a valid JSON string literal into its characters.
func splitString(literal string) []char {
	content := strings.TrimSuffix(strings.TrimPrefix(literal, `"`), `"`)
	var chars []char
	for len(content) > 0 {
		r, size := decodeChar(content)
		chars = append(chars, char{raw: content[:size], r: r})
		content = content[size:]
	}
	return chars
}

var escapedRunes = map[byte]rune{
	'"': '"', '\\': '\\', '/': '/', 'b': '\b', 'f': '\f', 'n': '\n', 'r': '\r', 't': '\t',
}

// decodeChar decodes the character at the start of a JSON string's content
// and reports how many bytes encode it. A \u escape of a surrogate pair is
// one character.
func decodeChar(s string) (rune, int) {
	if s[0] != '\\' || len(s) < 2 {
		return utf8.DecodeRuneInString(s)
	}
	if s[1] != 'u' {
		if r, ok := escapedRunes[s[1]]; ok {
			return r, 2
		}
		return utf8.RuneError, 2
	}
	r, ok := hexRune(s[2:])
	if !ok {
		return utf8.RuneError, 2
	}
	if utf16.IsSurrogate(r) && len(s) >= 12 && s[6:8] == `\u` {
		if low, ok := hexRune(s[8:]); ok {
			if pair := utf16.DecodeRune(r, low); pair != utf8.RuneError {
				return pair, 12
			}
		}
	}
	return r, 6
}

func hexRune(s string) (rune, bool) {
	if len(s) < 4 {
		return 0, false
	}
	n, err := strconv.ParseUint(s[:4], 16, 16)
	return rune(n), err == nil
}

// decodeString returns the value of a valid JSON string literal.
func decodeString(literal string) string {
	return gjson.Parse(literal).Str
}

// utf16Len is the length of s in UTF-16 code units, as Windows counts a
// command line.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}
