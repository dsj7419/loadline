package guardrail

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestCopy_NeverPitchesLimitStretching(t *testing.T) {
	phrases, skip := loadPhrases(t), listLines(t, "skip.txt")
	scanned := map[string]bool{}
	for _, name := range trackedFiles(t) {
		if skipped(skip, name) {
			continue
		}
		text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // Deleted, and the deletion not yet staged.
		}
		if err != nil {
			t.Fatal(err)
		}
		if isBinary(text) {
			continue
		}
		scanned[name] = true
		for _, problem := range copyProblems(name, text, kindOf(name), phrases) {
			t.Error(problem)
		}
	}

	for _, name := range []string{"README.md", "CHANGELOG.md", "internal/cli/cli.go", "web/src/components/App.tsx"} {
		if !scanned[name] {
			t.Errorf("%s was not checked", name)
		}
	}
}

// trackedFiles returns the path of every file git tracks, from the root.
func trackedFiles(t *testing.T) []string {
	t.Helper()
	files, err := outputInRoot(t.Context(), "git", "ls-files", "-z")
	if err != nil {
		t.Fatal(err)
	}
	// Looked at for the reason packageGraph opens the folders: the index
	// changes when a file is added.
	index, err := outputInRoot(t.Context(), "git", "rev-parse", "--git-path", "index")
	if err != nil {
		t.Fatal(err)
	}
	index = filepath.FromSlash(strings.TrimSpace(index))
	if !filepath.IsAbs(index) {
		index = filepath.Join(root, index)
	}
	if _, err := os.Stat(index); err != nil {
		t.Fatal(err)
	}
	return strings.FieldsFunc(files, func(r rune) bool { return r == 0 })
}

// listLines returns the lines of testdata/name without the blank ones and the
// comments.
func listLines(t *testing.T, name string) []string {
	t.Helper()
	list, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for line := range strings.Lines(string(list)) {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines
}

// loadPhrases returns the expressions in testdata/phrases.txt.
func loadPhrases(t *testing.T) []*regexp.Regexp {
	t.Helper()
	var phrases []*regexp.Regexp
	for _, line := range listLines(t, "phrases.txt") {
		phrase, err := regexp.Compile("(?i)" + line)
		if err != nil {
			t.Fatal(err)
		}
		phrases = append(phrases, phrase)
	}
	return phrases
}

// skipped reports whether one of the patterns, in the form testdata/skip.txt
// describes, matches the tracked file name.
func skipped(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(pattern string) bool {
		if folder, ok := strings.CutSuffix(pattern, "**"); ok {
			return strings.HasPrefix(name, folder)
		}
		if !strings.Contains(pattern, "/") {
			matched, err := path.Match(pattern, path.Base(name))
			return err == nil && matched
		}
		return pattern == name
	})
}

// isBinary reports whether text, a file's contents, is not text.
func isBinary(text []byte) bool {
	return bytes.IndexByte(text[:min(len(text), 8<<10)], 0) >= 0
}

// fileKind says which parts of a file are copy that a user may read.
type fileKind int

const (
	// textCopy is copy throughout.
	textCopy fileKind = iota
	// goCopy has copy in its string literals, struct tags aside.
	goCopy
	// scriptCopy, TypeScript, and styleCopy, CSS, may have copy anywhere but
	// in their comments.
	scriptCopy
	styleCopy
)

func kindOf(name string) fileKind {
	switch ext := path.Ext(name); {
	case ext == ".go":
		return goCopy
	case ext == ".css":
		return styleCopy
	case strings.HasPrefix(name, "web/src/") && (ext == ".ts" || ext == ".tsx"):
		return scriptCopy
	default:
		return textCopy
	}
}

// copyProblems reports each phrase that the copy in text, a file of that kind,
// matches, as "file:line: phrase", with the line where the match starts.
func copyProblems(name string, text []byte, kind fileKind, phrases []*regexp.Regexp) []string {
	var passages []passage
	switch kind {
	case textCopy:
		passages = joinLines(string(text), sameParagraph)
	case goCopy:
		var err error
		if passages, err = goPassages(name, text); err != nil {
			return []string{err.Error()}
		}
	case scriptCopy:
		passages = joinLines(withoutComments(string(text)), sameSentence)
	case styleCopy:
		passages = joinLines(withoutComments(string(text)), func(string, string) bool { return false })
	}

	var problems []string
	for _, p := range passages {
		for _, phrase := range phrases {
			for _, at := range phrase.FindAllStringIndex(p.text, -1) {
				problems = append(problems, fmt.Sprintf("%s:%d: %q matches %s", name, p.lineAt(at[0]), p.text[at[0]:at[1]], phrase))
			}
		}
	}
	return problems
}
