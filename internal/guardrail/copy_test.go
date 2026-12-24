package guardrail

import (
	"bytes"
	"errors"
	"fmt"
	"io"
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
	problems, read, err := wordingProblems(root, repositoryFiles(t), listLines(t, "skip.txt"), loadPhrases(t))
	if err != nil {
		t.Fatal(err)
	}

	for _, problem := range problems {
		t.Error(problem)
	}
	for _, name := range []string{"README.md", "CHANGELOG.md", "internal/cli/cli.go", "web/src/components/App.tsx"} {
		if !read[name] {
			t.Errorf("%s was not checked", name)
		}
	}
}

// newFileLimit is the size in bytes above which a file that git does not track
// is not read. The longest text these tests read is under a twentieth of it,
// so what exceeds it is a log or a dump that somebody left in the folder. A
// file git tracks is read whatever its size.
const newFileLimit = 1 << 20

// wordingProblems reports each phrase that the copy in files, by their paths
// from dir, matches, and the names of those it has read. It leaves out what
// skip lists, and what is no text.
func wordingProblems(dir string, files []repositoryFile, skip []string, phrases []*regexp.Regexp) (problems []string, read map[string]bool, err error) {
	read = map[string]bool{}
	for _, file := range files {
		if skipped(skip, file.name) {
			continue
		}
		text, isText, err := readCopy(filepath.Join(dir, filepath.FromSlash(file.name)), file.tracked)
		if errors.Is(err, fs.ErrNotExist) {
			continue // Deleted, and the deletion not yet staged.
		}
		if err != nil {
			return nil, nil, err
		}
		if !isText {
			continue
		}
		read[file.name] = true
		for _, problem := range copyProblems(file.name, text, kindOf(file.name), phrases) {
			if !file.tracked {
				problem += ", in a file git does not track"
			}
			problems = append(problems, problem)
		}
	}
	return problems, read, nil
}

// readCopy returns the text of a file, unless it is none that these tests
// read.
func readCopy(name string, tracked bool) (text []byte, isText bool, err error) {
	info, err := os.Stat(name)
	if err != nil {
		return nil, false, err
	}
	// git lists a link to a folder as it does a file.
	if !info.Mode().IsRegular() || !tracked && info.Size() > newFileLimit {
		return nil, false, nil
	}
	file, err := os.Open(name)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = file.Close() }() // Only read.
	return readText(file)
}

// readText returns what r holds, unless that is not text. It goes by the
// start, and then reads no further: a disk image can be larger than memory.
func readText(r io.Reader) (text []byte, isText bool, err error) {
	start, err := io.ReadAll(io.LimitReader(r, 8<<10))
	if err != nil || bytes.IndexByte(start, 0) >= 0 {
		return nil, false, err
	}
	rest, err := io.ReadAll(r)
	if err != nil {
		return nil, false, err
	}
	return append(start, rest...), true, nil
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
// describes, matches the file name.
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

// fileKind says which parts of a file are copy that a user may read.
type fileKind int

const (
	// textCopy is copy throughout.
	textCopy fileKind = iota
	// goCopy has copy in its string literals, struct tags aside.
	goCopy
	// scriptCopy, TypeScript, may have copy anywhere but in its comments and
	// its class attributes.
	scriptCopy
	// styleCopy, CSS, has copy in its strings.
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
		passages = textPassages(string(text))
	case goCopy:
		var err error
		if passages, err = goPassages(name, text); err != nil {
			return []string{err.Error()}
		}
	case scriptCopy:
		passages = scriptPassages(string(text))
	case styleCopy:
		passages = stylePassages(string(text))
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
