package guardrail

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"regexp"
	"slices"
	"strings"
)

// passage is copy that reads as one text, however the file lays it out.
type passage struct {
	text  string
	parts []part
}

// part says that the text from offset on comes from that line of the file.
type part struct{ offset, line int }

func (p *passage) add(text string, line int) {
	p.parts = append(p.parts, part{offset: len(p.text), line: line})
	p.text += text
}

func (p passage) lineAt(offset int) int {
	next := slices.IndexFunc(p.parts, func(part part) bool { return part.offset > offset })
	if next < 0 {
		next = len(p.parts)
	}
	return p.parts[next-1].line
}

// joinLines returns the lines of text, each joined with a space to the one
// before it where continues says it goes on from it.
func joinLines(text string, continues func(before, line string) bool) []passage {
	var passages []passage
	before, number := "", 0
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		number++
		if number > 1 && continues(before, line) {
			passages[len(passages)-1].add(" "+line, number)
		} else {
			p := passage{}
			p.add(line, number)
			passages = append(passages, p)
		}
		before = line
	}
	return passages
}

var (
	// ownLine matches a line of text that no other goes on from or into: a
	// blank one, a heading, a table's row or a code fence.
	ownLine  = regexp.MustCompile("^(?:$|#{1,6} |\\||```|~~~)")
	listItem = regexp.MustCompile(`^(?:[-*+]|\d+[.)]) `)

	endsInWord     = regexp.MustCompile(`[\pL\pN],?$`)
	startsWithWord = regexp.MustCompile(`^[\pL\pN]`)
)

func sameParagraph(before, line string) bool {
	return !ownLine.MatchString(before) && !ownLine.MatchString(line) && !listItem.MatchString(line)
}

// sameSentence tells wrapped JSX text, and a wrapped template string, from two
// statements or two elements of a list, which have punctuation between them.
func sameSentence(before, line string) bool {
	return endsInWord.MatchString(before) && startsWithWord.MatchString(line)
}

// goPassages returns the string literals of a Go file, those added together
// as one passage.
func goPassages(name string, source []byte) ([]passage, error) {
	positions := token.NewFileSet()
	file, err := parser.ParseFile(positions, name, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("find the string literals: %w", err)
	}

	var passages []passage
	read := map[ast.Expr]bool{}
	ast.Inspect(file, func(n ast.Node) bool {
		if field, ok := n.(*ast.Field); ok && field.Tag != nil {
			read[field.Tag] = true
		}
		expr, ok := n.(ast.Expr)
		if !ok {
			return true
		}
		var p passage
		for _, term := range terms(expr) {
			literal, ok := term.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING || read[literal] {
				passages, p = append(passages, p), passage{}
				continue
			}
			read[literal] = true
			line, raw := positions.Position(literal.Pos()).Line, strings.HasPrefix(literal.Value, "`")
			for text := range strings.Lines(unquoted(literal)) {
				p.add(text, line)
				if raw {
					line++
				}
			}
		}
		passages = append(passages, p)
		return true
	})
	return passages, nil
}

// terms returns what a sum adds up, and any other expression as it is.
func terms(expr ast.Expr) []ast.Expr {
	switch e := expr.(type) {
	case *ast.ParenExpr:
		return terms(e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return append(terms(e.X), terms(e.Y)...)
		}
	}
	return []ast.Expr{expr}
}

// withoutComments takes the comments out of a TypeScript or CSS file and
// keeps its lines. A quote stays open to the end of its line at most, since
// the apostrophe in JSX text never closes. A comment after one is then kept,
// which is better than taking copy for a comment.
func withoutComments(text string) string {
	var kept strings.Builder
	quote := byte(0)
	for i := 0; i < len(text); i++ {
		if quote == 0 && strings.HasPrefix(text[i:], "/*") {
			if comment, _, closed := strings.Cut(text[i+2:], "*/"); closed {
				kept.WriteString(" " + strings.Repeat("\n", strings.Count(comment, "\n")))
				i += len(comment) + 3
				continue
			}
		}
		// The slashes after a colon are an address's, outside a string as well.
		if quote == 0 && strings.HasPrefix(text[i:], "//") && !strings.HasSuffix(text[:i], ":") {
			comment, _, _ := strings.Cut(text[i:], "\n")
			i += len(comment) - 1
			continue
		}
		c := text[i]
		kept.WriteByte(c)
		switch {
		case quote != 0 && c == '\\' && i+1 < len(text):
			i++
			kept.WriteByte(text[i])
		case quote != 0 && (c == quote || c == '\n' && quote != '`'):
			quote = 0
		case quote == 0 && strings.IndexByte("\"'`", c) >= 0:
			quote = c
		}
	}
	return kept.String()
}
