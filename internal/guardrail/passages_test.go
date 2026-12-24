package guardrail

import (
	"cmp"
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

// wholeText is a file as one passage.
func wholeText(text string) passage {
	p := passage{text: text}
	offset, number := 0, 1
	for line := range strings.Lines(text) {
		p.parts = append(p.parts, part{offset: offset, line: number})
		offset += len(line)
		number++
	}
	return p
}

// passageBuilder puts a passage together. A log can be one paragraph of
// millions of words, too many to copy the text again for each.
type passageBuilder struct {
	text  strings.Builder
	parts []part
}

func (b *passageBuilder) add(text string, line int) {
	b.parts = append(b.parts, part{offset: b.text.Len(), line: line})
	b.text.WriteString(text)
}

func (b *passageBuilder) passage() passage {
	return passage{text: b.text.String(), parts: b.parts}
}

func (p passage) lineAt(offset int) int {
	at, starts := slices.BinarySearchFunc(p.parts, offset, func(part part, offset int) int { return cmp.Compare(part.offset, offset) })
	if !starts {
		at--
	}
	return p.parts[at].line
}

var (
	// word is what stands between two spaces of any kind.
	word = regexp.MustCompile(`[^\s\pZ]+`)
	// mark is what makes a line a heading, a quote, or a comment of a script,
	// a batch file or a settings file.
	mark = regexp.MustCompile(`^\s*((?:>\s?)+|#+|//+|::|(?i:@?rem)\s)?`)
)

// paragraphs returns the lines of p, each joined to the one before it where
// continues says that it goes on from it. Their marks are left out, and there
// is one space between two words.
func (p passage) paragraphs(continues func(before, line string) bool) []passage {
	var built []*passageBuilder
	before, start := "", 0
	for line := range strings.Lines(p.text) {
		if start == 0 || !continues(before, line) {
			built = append(built, &passageBuilder{})
		}
		into := built[len(built)-1]
		text := len(mark.FindString(line))
		for _, at := range word.FindAllStringIndex(line[text:], -1) {
			into.add(" "+line[text+at[0]:text+at[1]], p.lineAt(start+text+at[0]))
		}
		before = line
		start += len(line)
	}
	var paragraphs []passage
	for _, b := range built {
		paragraphs = append(paragraphs, b.passage())
	}
	return paragraphs
}

var (
	// ownLine matches a line of text that no other goes on from or into: a
	// blank one, a table's row or a code fence.
	ownLine  = regexp.MustCompile("^(?:$|\\||```|~~~)")
	listItem = regexp.MustCompile(`^(?:[-*+]|\d+[.)]) `)
	// columns matches a line of help text that names a command or a flag and
	// describes it further to the right.
	columns = regexp.MustCompile(`\S(?:  |\t)\s*\S`)

	endsInWord     = regexp.MustCompile(`[\pL\pN],?$`)
	startsWithWord = regexp.MustCompile(`^[\pL\pN]`)
)

func sameParagraph(before, line string) bool {
	markBefore, before := cutMark(before)
	mark, line := cutMark(line)
	return mark == markBefore && !ownLine.MatchString(before) && !ownLine.MatchString(line) && !listItem.MatchString(line)
}

// cutMark returns the mark a line starts with, however it is spaced, and the
// text after it.
func cutMark(line string) (marked, text string) {
	marked = mark.FindString(line)
	return strings.Join(strings.Fields(marked), ""), strings.TrimSpace(line[len(marked):])
}

func sameHelpText(before, line string) bool {
	return sameParagraph(before, line) && !columns.MatchString(line)
}

// sameSentence tells wrapped JSX text, and a wrapped template string, from two
// statements or two elements of a list, which have punctuation between them.
func sameSentence(before, line string) bool {
	return endsInWord.MatchString(strings.TrimSpace(before)) && startsWithWord.MatchString(strings.TrimSpace(line))
}

var (
	// element matches what a phrase can have between two of its words in HTML
	// and JSX: a tag without attributes, or a space written out.
	element = regexp.MustCompile(`</?[A-Za-z][\w.]*\s*/?>|&nbsp;|\{(?:' '|" ")\}`)
	// emphasis matches the marks of emphasis and of a link's text.
	emphasis = regexp.MustCompile(`\*+\b|\b\*+|\b_+|_+\b|[\[\]]`)
	// addition matches where one TypeScript string is added to another.
	addition = regexp.MustCompile("['\"`]\\s*\\+\\s*['\"`]")
)

// textPassages returns the paragraphs of a document or a settings file.
func textPassages(text string) []passage {
	return wholeText(blankEach(emphasis, blankEach(element, text))).paragraphs(sameParagraph)
}

// scriptPassages returns the text of a TypeScript file.
func scriptPassages(text string) []passage {
	return wholeText(blankEach(addition, blankEach(element, withoutComments(text)))).paragraphs(sameSentence)
}

// blank puts spaces in the place of text and keeps its lines.
func blank(text string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		return ' '
	}, text)
}

func blankEach(pattern *regexp.Regexp, text string) string {
	return pattern.ReplaceAllStringFunc(text, blank)
}

var (
	styleToken = regexp.MustCompile(`(?s)/\*.*?\*/|"(?:[^"\\\n]|\\.)*"|'(?:[^'\\\n]|\\.)*'|\s+|.`)
	// styleEscape matches a character given by its number, which in copy is a
	// line break or a space of some kind, and a string's own line break.
	styleEscape = regexp.MustCompile(`\\(?:[0-9A-Fa-f]{1,6}\s?|\n)`)
)

// stylePassages returns the strings of a stylesheet, which shows no other
// text. Those with only space between them are one, as a value of content has
// them.
func stylePassages(text string) []passage {
	var values []*passageBuilder
	line, together := 1, false
	for _, found := range styleToken.FindAllString(text, -1) {
		switch {
		case strings.HasPrefix(found, "/*") || strings.TrimSpace(found) == "":
		case len(found) > 1:
			if !together {
				values = append(values, &passageBuilder{})
			}
			values[len(values)-1].add(styleEscape.ReplaceAllString(found[1:len(found)-1], " "), line)
			together = true
		default:
			together = false
		}
		line += strings.Count(found, "\n")
	}

	var passages []passage
	for _, value := range values {
		passages = append(passages, value.passage().paragraphs(sameParagraph)...)
	}
	return passages
}

// goPassages returns the text in the string literals of a Go file, those
// added together as one.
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
		together := &passageBuilder{}
		for _, term := range terms(expr) {
			literal, ok := term.(*ast.BasicLit)
			if !ok || literal.Kind != token.STRING || read[literal] {
				passages = append(passages, together.passage().paragraphs(sameHelpText)...)
				together = &passageBuilder{}
				continue
			}
			read[literal] = true
			line, raw := positions.Position(literal.Pos()).Line, strings.HasPrefix(literal.Value, "`")
			for text := range strings.Lines(unquoted(literal)) {
				together.add(text, line)
				if raw {
					line++
				}
			}
		}
		passages = append(passages, together.passage().paragraphs(sameHelpText)...)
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

// withoutComments blanks the comments and the class attributes of a
// TypeScript file. A quote stays open to the end of its line at most, since
// the apostrophe in JSX text never closes. A comment after one is then kept,
// which is better than taking copy for a comment.
func withoutComments(text string) string {
	var kept strings.Builder
	quote := byte(0)
	for i := 0; i < len(text); i++ {
		if quote == 0 {
			if length := notCopy(text, i); length > 0 {
				kept.WriteString(blank(text[i : i+length]))
				i += length - 1
				continue
			}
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

var (
	blockComment   = regexp.MustCompile(`(?s)\A/\*.*?\*/`)
	lineComment    = regexp.MustCompile(`\A//(?:[ \t/].*)?(?m:$)`)
	classAttribute = regexp.MustCompile(`\Aclass(?:Name)?=(?:"[^"]*"|'[^']*'|\{)`)
)

// notCopy returns the length of the comment or the class attribute that
// starts at text[i:], or 0 when none does. JSX text has the marks of a
// comment too, in a pattern such as ~/work/** or an address, but not after a
// space or a bracket and, for two slashes, before a space. A comment laid out
// in another way is read as copy, and can only cause a false alarm.
func notCopy(text string, i int) int {
	if i > 0 && strings.IndexByte(" \t\n({,;", text[i-1]) < 0 {
		return 0
	}
	text = text[i:]
	attribute := classAttribute.FindString(text)
	if value, expression := strings.CutSuffix(attribute, "{"); expression {
		if length := bracedLength(text[len(value):]); length > 0 {
			return len(value) + length
		}
		return 0
	}
	return max(len(attribute), len(blockComment.FindString(text)), len(lineComment.FindString(text)))
}

// bracedLength returns the length of the expression in braces that text
// starts with, or 0 when they never close.
func bracedLength(text string) int {
	depth := 0
	for i := range len(text) {
		switch text[i] {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth == 0 {
			return i + 1
		}
	}
	return 0
}
