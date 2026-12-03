package sessionui

import (
	"regexp"
	"sort"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type markdownTask struct {
	Line, Offset int // one-based source line and byte offset of the check character
	Checked      bool
	Label        string
}

// Retain the bullet's position before the parser consumes its container prefix.
// A paragraph can become the first visible child after a reference definition.
type sourceListItem struct{ parser.BlockParser }

func (p sourceListItem) Open(parent ast.Node, reader text.Reader, ctx parser.Context) (ast.Node, parser.State) {
	_, line := reader.PeekLine()
	node, state := p.BlockParser.Open(parent, reader, ctx)
	if node != nil {
		node.SetAttributeString("bulletOffset", line.Start)
	}
	return node, state
}

var taskMarkdown = goldmark.New(
	goldmark.WithExtensions(extension.Table, extension.Footnote),
	goldmark.WithParserOptions(parser.WithBlockParsers(util.Prioritized(sourceListItem{parser.NewListItemParser()}, 399))),
)

// A following line can introduce a task only after a bare bullet. The rest
// of its prefix may contain the indentation and blockquotes of the list.
var taskPrefix = regexp.MustCompile(`^[ \t]*(?:[-+*]|[0-9]+[.)])(?:[ \t]+|\n(?:[ \t]*>)*[ \t]*)$`)

// A task starts the first paragraph of a parsed list item. A literal marker in
// a code block, a later paragraph, or a link label is ordinary markdown.
func markdownTasks(source string) []markdownTask {
	const bom = "\ufeff"
	content := strings.TrimPrefix(source, bom)
	base := len(source) - len(content)
	if !strings.Contains(content, "[") {
		return nil
	}
	// The parser expects LF. Remember each line's original byte position so
	// selecting a checkbox never rewrites line endings or counts runes as bytes.
	type lineStart struct{ parsed, original int }
	lines := []lineStart{{0, base}}
	raw := make([]byte, 0, len(content))
	for i := 0; i < len(content); i++ {
		b := content[i]
		if b == '\r' {
			if i+1 < len(content) && content[i+1] == '\n' {
				i++
			}
			b = '\n'
		}
		raw = append(raw, b)
		if b == '\n' {
			lines = append(lines, lineStart{len(raw), base + i + 1})
		}
	}
	document := taskMarkdown.Parser().Parse(text.NewReader(raw))
	var tasks []markdownTask
	ast.Walk(document, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n.Kind() != ast.KindListItem {
			return ast.WalkContinue, nil
		}
		first := n.FirstChild()
		if first == nil || (first.Kind() != ast.KindTextBlock && first.Kind() != ast.KindParagraph) || first.Lines().Len() == 0 {
			return ast.WalkContinue, nil
		}
		segment := first.Lines().At(0)
		bullet, ok := n.AttributeString("bulletOffset")
		if !ok || !taskPrefix.Match(raw[bullet.(int):segment.Start]) {
			return ast.WalkContinue, nil
		}
		line := raw[segment.Start:segment.Stop]
		if len(line) < 3 || line[0] != '[' || line[2] != ']' || strings.IndexByte(" xX", line[1]) < 0 {
			return ast.WalkContinue, nil
		}
		tail := line[3:]
		if len(tail) == 0 || (tail[0] != ' ' && tail[0] != '\t' && tail[0] != '\r' && tail[0] != '\n') {
			return ast.WalkContinue, nil
		}
		label := strings.Trim(string(tail), " \t\r\n")
		if label == "" && first.Lines().Len() > 1 {
			continuation := first.Lines().At(1)
			label = strings.Trim(string(continuation.Value(raw)), " \t\r\n")
		}
		if label != "" {
			row := sort.Search(len(lines), func(i int) bool { return lines[i].parsed > segment.Start }) - 1
			tasks = append(tasks, markdownTask{
				Line: row + 1, Offset: lines[row].original + segment.Start - lines[row].parsed + 1,
				Checked: line[1] != ' ', Label: label,
			})
		}
		return ast.WalkContinue, nil
	})
	// Footnote blocks can occur earlier in source than their rendered order.
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].Offset < tasks[j].Offset })
	return tasks
}
