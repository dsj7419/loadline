package accountsetup

import (
	"bytes"
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	memoryFile = "CLAUDE.md"
	// memoryImport has Claude Code read the main account's CLAUDE.md where the
	// line stands in another one.
	memoryImport = "@~/.claude/CLAUDE.md"
	// maxMemory is the size in bytes over which Claude Code skips a CLAUDE.md.
	maxMemory = 4 << 20
)

// sharesMemory reports whether the CLAUDE.md in folder clearly imports the one
// in main, or is that file. The error says why its lines cannot tell.
func sharesMemory(fsys FS, main, folder string) (bool, error) {
	path := filepath.Join(folder, memoryFile)
	if leadToOne(fsys, path, filepath.Join(main, memoryFile)) {
		return true, nil
	}
	content, err := fsys.ReadFile(path)
	if err != nil {
		return false, err
	}
	switch {
	case len(content) > maxMemory:
		return false, errors.New("it is over 4 MiB, and Claude Code skips such a file")
	case bytes.HasPrefix(content, []byte("\xff\xfe")), bytes.HasPrefix(content, []byte("\xfe\xff")):
		return false, errors.New("it is in UTF-16; save it as UTF-8")
	}
	return importsMemory(strings.TrimPrefix(string(content), "\ufeff")), nil
}

// openEnded is what a code block, a comment or another part that Claude Code may
// not read begins with, where importsMemory does not look for its end.
var openEnded = regexp.MustCompile("(?i)```|~~~|<[!?]|<(pre|script|style|textarea)")

// importsMemory reports whether memoryImport clearly stands in the text of the
// Markdown in text. Claude Code reads an import where white space or the start
// of the file stands before it, and skips code spans and fenced code blocks.
//
// Only a Markdown parser could tell in every case. What this cannot tell counts
// as not read, and then nobody is told that instructions are shared that are
// not. That holds for an import
//   - after anything openEnded, but for a code block between two lines that
//     hold nothing else and that no list or quote can have ended early;
//   - on a line with a backtick, a tag or a link, or after one in the same
//     paragraph that can go on there;
//   - on a line with white space as wide as an indented code block has.
func importsMemory(text string) bool {
	fence, fenceIndent, unsure := "", 0, false
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, " \t\r\n")
		content := strings.TrimLeft(line, " ")
		indent, marks := len(line)-len(content), fenceMarks(content)
		switch {
		case fence != "" && line != "" && indent < fenceIndent:
			return false
		case fence != "" && marks == content && strings.HasPrefix(marks, fence):
			if indent > 3 {
				return false
			}
			fence = ""
		case fence != "":
		case marks != "" && !unsure && !strings.Contains(content[len(marks):], "`"):
			fence, fenceIndent = marks, indent
		case openEnded.MatchString(line):
			return false
		case line == "":
			unsure = false
		case strings.ContainsAny(line, "`<["):
			unsure = unsure || strings.ContainsAny(line, "<[") || !spansEnd(line)
		case !unsure && !strings.Contains(line, "    ") && !strings.Contains(line, "\t"):
			if slices.Contains(strings.Fields(line), memoryImport) {
				return true
			}
		}
	}
	return false
}

// spansEnd reports whether every code span in line certainly ends in it.
func spansEnd(line string) bool {
	return strings.Count(line, "`")%2 == 0 && !strings.Contains(line, "``") && !strings.Contains(line, "\\`")
}

// fenceMarks returns the backticks or tildes that line starts with where they
// are enough for the fence of a code block, or "".
func fenceMarks(line string) string {
	for _, mark := range []string{"`", "~"} {
		if marks := line[:len(line)-len(strings.TrimLeft(line, mark))]; len(marks) >= 3 {
			return marks
		}
	}
	return ""
}
