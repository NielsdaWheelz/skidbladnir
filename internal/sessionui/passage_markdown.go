package sessionui

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// Goldmark retains the destination, but discards the end offset of its source
// spelling. Record the parser's own consumption, including nested parentheses,
// reference labels and optional titles. Do not search for the next ')'.
type locatedLinks struct{ parser.InlineParser }
type linkExtent struct{ labelEnd, end int }

var linkOffsets = parser.NewContextKey()

func (l locatedLinks) Parse(parent ast.Node, r text.Reader, pc parser.Context) ast.Node {
	_, before := r.Position()
	n := l.InlineParser.Parse(parent, r, pc)
	switch n.(type) {
	case *ast.Image, *ast.Link:
		_, after := r.Position()
		pc.Get(linkOffsets).(map[ast.Node]linkExtent)[n] = linkExtent{before.Start, after.Start}
	}
	return n
}

func (l locatedLinks) CloseBlock(n ast.Node, r text.Reader, pc parser.Context) {
	l.InlineParser.(parser.CloseBlocker).CloseBlock(n, r, pc)
}

var passageMarkdown = func() parser.Parser {
	in := parser.DefaultInlineParsers()
	for i, p := range in {
		if p.Value == parser.NewLinkParser() {
			in[i].Value = locatedLinks{p.Value.(parser.InlineParser)}
		}
	}
	p := parser.NewParser(parser.WithBlockParsers(parser.DefaultBlockParsers()...), parser.WithInlineParsers(in...), parser.WithParagraphTransformers(parser.DefaultParagraphTransformers()...))
	// Discover URL-shaped tokens, including local hosts and IP addresses. The
	// destination still goes through webTarget before it reaches the terminal.
	const linkTail = `[^[:space:][:cntrl:]<>"]+`
	links := extension.NewLinkify(
		extension.WithLinkifyURLRegexp(regexp.MustCompile(`^https?://`+linkTail)),
		extension.WithLinkifyWWWRegexp(regexp.MustCompile(`^www\.`+linkTail)),
	)
	return goldmark.New(goldmark.WithParser(p), goldmark.WithExtensions(extension.Strikethrough, extension.Table, links)).Parser()
}()

type markdownReader struct {
	source string
	data   []byte
	at     int // first physical line not consumed by a block
	out    []setLine
	cells  cellIndex
	links  map[ast.Node]linkExtent
}

func markdownLines(s string) []setLine {
	d := markdownReader{source: s, data: []byte(s), links: make(map[ast.Node]linkExtent)}
	pc := parser.NewContext()
	pc.Set(linkOffsets, d.links)
	doc := passageMarkdown.Parse(text.NewReader(d.data), parser.WithContext(pc))
	for n := doc.FirstChild(); n != nil; n = n.NextSibling() {
		d.block(n, "", nil)
	}
	d.gap(len(s))
	if len(d.out) == 0 {
		return []setLine{{}}
	}
	if d.cells != nil {
		for _, l := range d.out {
			for i, p := range l.pairs {
				l.pairs[i] = delimiterPair{d.boundary(p.open, false), d.boundary(p.inside, true), d.boundary(p.outside, false), d.boundary(p.close, true)}
			}
		}
	}
	return d.out
}

func (d *markdownReader) lineEnd(at int) int {
	n := strings.IndexByte(d.source[at:], '\n')
	if n < 0 {
		return len(d.source)
	}
	return at + n + 1
}

func (d *markdownReader) gap(to int) {
	// Unclaimed source lines, including reference definitions, remain verbatim.
	for d.at < to {
		end := min(to, d.lineEnd(d.at))
		raw := strings.TrimSuffix(strings.TrimSuffix(d.source[d.at:end], "\n"), "\r")
		l := setLine{origin: d.at}
		d.literal(&l, d.at, d.at+len(raw), span{})
		d.out = append(d.out, l)
		d.at = end
	}
}

// Syntax is ASCII, but a combining mark following a delimiter can belong to
// the delimiter's grapheme. Keep the whole grapheme addressable.
func (d *markdownReader) boundary(at int, forward bool) int {
	if at <= 0 || at >= len(d.source) || d.source[at] < 128 && !(d.source[at] == '\n' && d.source[at-1] == '\r') {
		return at
	}
	if d.cells == nil {
		d.cells = appendCells(nil, d.source)
	}
	if d.cells[at] != 0 {
		return at
	}
	if forward {
		return d.cells.next(at)
	}
	return d.cells.previous(at)
}

func (d *markdownReader) literal(l *setLine, a, z int, style span) {
	if a >= z {
		return
	}
	a = d.boundary(a, false)
	z = d.boundary(z, true)
	if len(l.runs) > 0 {
		a = max(a, l.runs[len(l.runs)-1].end)
	}
	if a < z {
		style.text = d.source[a:z]
		l.runs = append(l.runs, setRun{span: style, start: a, end: z})
	}
}

func (d *markdownReader) block(n ast.Node, prefix string, marker *setRun) {
	switch n := n.(type) {
	case *ast.List, *ast.Blockquote, *ast.ListItem:
		if _, yes := n.(*ast.Blockquote); yes {
			prefix += "▏ "
		}
		if _, yes := n.(*ast.ListItem); yes {
			list := n.Parent().(*ast.List)
			a := n.Pos()
			z := a + strings.IndexByte(d.source[a:], list.Marker) + 1
			end := z
			for end < len(d.source) && (d.source[end] == ' ' || d.source[end] == '\t') {
				end++
			}
			label := "•"
			if list.IsOrdered() {
				label = d.source[a:z]
			}
			marker = &setRun{span: span{text: label, role: quietRole}, start: a, end: end, substitute: true}
			if n.FirstChild() == nil {
				base := a
				for base > d.at && d.source[base-1] != '\n' {
					base--
				}
				d.gap(base)
				d.out = append(d.out, setLine{prefix: prefix, runs: []setRun{*marker}})
				d.at = d.lineEnd(a)
			}
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			d.block(c, prefix, marker)
			if marker != nil {
				prefix += strings.Repeat(" ", ansi.StringWidth(marker.text)+1)
				marker = nil
			}
		}
		return
	}

	start := n.Pos()
	segments := n.Lines()
	if (n.Kind() == ast.KindParagraph || n.Kind() == ast.KindTextBlock) && segments.Len() > 0 {
		start = segments.At(0).Start
	}
	if start < 0 {
		return
	}
	// The physical-line prefix (indent, list marker, quote marker) belongs
	// to this block. Paragraph source segments have already stripped it.
	base := start
	for base > d.at && d.source[base-1] != '\n' {
		base--
	}
	d.gap(base)
	l := setLine{origin: start, prefix: prefix}
	if marker != nil {
		l.runs = append(l.runs, *marker, markRun(" "))
		l.hang = ansi.StringWidth(marker.text) + 1
	}
	style := span{}
	if strings.Contains(prefix, "▏") {
		style.role = quietRole
	}
	switch n := n.(type) {
	case *ast.Paragraph, *ast.TextBlock, *ast.Heading:
		if segments.Len() == 0 && n.FirstChild() == nil && n.Kind() != ast.KindHeading {
			return
		}
		l.prose = true
		if n.Kind() == ast.KindHeading {
			style.bold = true
			if len(d.out) > 0 && len(d.out[len(d.out)-1].runs) > 0 {
				d.out = append(d.out, setLine{origin: start})
			}
		}
		for c := n.FirstChild(); c != nil; c = c.NextSibling() {
			d.inline(c, style, &l)
		}
		d.out = append(d.out, l)
		end := d.lineEnd(start)
		if segments.Len() > 0 {
			last := segments.At(segments.Len() - 1)
			end = d.lineEnd(max(last.Start, last.Stop-1))
		}
		if n.Kind() == ast.KindHeading && end < len(d.source) {
			// A setext underline immediately follows its parsed content.
			if d.source[start] != '#' {
				maybe := strings.TrimSpace(strings.TrimLeft(d.source[end:d.lineEnd(end)], " >\t"))
				if maybe != "" && (strings.Trim(maybe, "=") == "" || strings.Trim(maybe, "-") == "") {
					end = d.lineEnd(end)
				}
			}
		}
		d.at = end
	case *ast.ThematicBreak:
		l.runs = append(l.runs, markRun("────"))
		d.out = append(d.out, l)
		d.at = d.lineEnd(start)
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		f, fenced := n.(*ast.FencedCodeBlock)
		if fenced {
			d.at = d.lineEnd(start)
		}
		// Tokenise all the code together, so a multiline comment or string
		// carries its lexical context across physical rows. Token offsets
		// address the assembled code; segment offsets address the source.
		var code strings.Builder
		var tokens chroma.Iterator
		if fenced && len(f.Language(d.data)) > 0 {
			for i := 0; i < segments.Len(); i++ {
				s := segments.At(i)
				code.WriteString(d.source[s.Start:s.Stop])
			}
			if lexer := lexers.Get(string(f.Language(d.data))); lexer != nil {
				tokens, _ = lexer.Tokenise(&chroma.TokeniseOptions{State: "root"}, code.String())
			}
		}
		token := chroma.Token{}
		for i := 0; i < segments.Len(); i++ {
			s := segments.At(i)
			codeLine := setLine{origin: s.Start, prefix: prefix + "  "}
			a := s.Start
			visibleEnd := a + len(strings.TrimSuffix(strings.TrimSuffix(d.source[a:s.Stop], "\n"), "\r"))
			for a < s.Stop {
				if tokens != nil && token.Value == "" {
					token = tokens()
					if token == chroma.EOF {
						tokens = nil
					}
				}
				z := s.Stop
				font := span{}
				if token.Value != "" {
					z = min(z, a+len(token.Value))
					if !strings.HasPrefix(token.Value, d.source[a:z]) {
						// A lexer may normalise its input. Its colours have no
						// authority to move a byte in the displayed source.
						tokens = nil
						token = chroma.Token{}
						z = s.Stop
					} else {
						switch {
						case token.Type.InCategory(chroma.Keyword):
							font.role = frostRole
						case token.Type.InSubCategory(chroma.LiteralString):
							font.role = mossRole
						case token.Type.InCategory(chroma.Comment):
							font.role = faintRole
							font.italic = true
						}
						token.Value = token.Value[z-a:]
					}
				}
				d.literal(&codeLine, a, min(z, visibleEnd), font)
				a = z
			}
			d.out = append(d.out, codeLine)
			d.at = s.Stop
		}
		if fenced && d.at < len(d.source) {
			z := d.lineEnd(d.at)
			closing := strings.TrimSpace(strings.TrimLeft(d.source[d.at:z], " >\t"))
			if len(closing) >= 3 && strings.Trim(closing, d.source[start:start+1]) == "" {
				d.at = z
			}
		}
	case *ext.Table:
		d.table(n, l, style)
	case *ast.HTMLBlock:
		end := d.lineEnd(start)
		if segments.Len() > 0 {
			end = segments.At(segments.Len() - 1).Stop
		}
		if n.HasClosure() {
			end = n.ClosureLine.Stop
		}
		d.gap(end)
	}
}

func (d *markdownReader) inline(n ast.Node, font span, l *setLine) (int, int) {
	switch n := n.(type) {
	case *ast.Text:
		a, z := n.Segment.Start, n.Segment.Stop
		d.literal(l, a, z, font)
		if n.SoftLineBreak() || n.HardLineBreak() {
			end := d.lineEnd(z)
			if end > z && d.source[end-1] == '\n' {
				if n.HardLineBreak() {
					tail := strings.TrimSuffix(strings.TrimSuffix(d.source[z:end], "\n"), "\r")
					d.literal(l, z, z+len(tail), font)
					d.out = append(d.out, *l)
					*l = setLine{origin: end, prose: true, prefix: l.prefix + strings.Repeat(" ", l.hang)}
				} else {
					font.text = " "
					l.runs = append(l.runs, setRun{span: font, start: z, end: end, substitute: true})
				}
			}
		}
		return a, z
	case *ast.RawHTML:
		a, z := n.Segments.At(0).Start, n.Segments.At(n.Segments.Len()-1).Stop
		for at := a; at < z; {
			stop := min(d.lineEnd(at), z)
			shown := strings.TrimSuffix(strings.TrimSuffix(d.source[at:stop], "\n"), "\r")
			d.literal(l, at, at+len(shown), font)
			if stop < z {
				d.out = append(d.out, *l)
				*l = setLine{origin: stop, prefix: l.prefix}
			}
			at = stop
		}
		return a, z
	case *ast.AutoLink:
		a := n.Pos()
		label := string(n.Label(d.data))
		font.link = webTarget(string(n.URL(d.data)), len(n.Protocol) != 0)
		if d.source[a] == '<' {
			z := a + len(label) + 2
			font.under = ansi.UnderlineSingle
			d.literal(l, a+1, z-1, font)
			l.pairs = append(l.pairs, delimiterPair{a, a + 1, z - 1, z})
			return a, z
		}
		// Linkify emits a mid-line trigger as text before the autolink.
		if !strings.HasPrefix(d.source[a:], label) {
			a++
		}
		z := a + len(label)
		if font.link != "" {
			font.under = ansi.UnderlineSingle
		}
		d.literal(l, a, z, font)
		return a, z
	case *ast.CodeSpan:
		a := n.Pos()
		first := n.FirstChild().(*ast.Text).Segment.Start
		last := n.LastChild().(*ast.Text).Segment.Stop
		size := 0
		for a+size < len(d.source) && d.source[a+size] == '`' {
			size++
		}
		z := last
		for z < len(d.source) && d.source[z] != '`' {
			z++
		}
		z += size
		font.role = frostRole
		for child := n.FirstChild(); child != nil; child = child.NextSibling() {
			s := child.(*ast.Text).Segment
			raw := d.source[s.Start:s.Stop]
			trim := strings.TrimSuffix(strings.TrimSuffix(raw, "\n"), "\r")
			d.literal(l, s.Start, s.Start+len(trim), font)
			if len(trim) < len(raw) {
				font.text = " "
				l.runs = append(l.runs, setRun{span: font, start: s.Start + len(trim), end: s.Stop, substitute: true})
			}
		}
		l.pairs = append(l.pairs, delimiterPair{a, first, last, z})
		return a, z
	}
	count := 0
	switch k := n.(type) {
	case *ast.Emphasis:
		count = k.Level
		if count == 2 {
			font.bold = true
		} else {
			font.italic = true
		}
	case *ext.Strikethrough:
		count = 1
		font.strike = true
	case *ast.Link:
		font.under = ansi.UnderlineSingle
		font.link = webTarget(string(k.Destination), false)
	case *ast.Image:
		l.runs = append(l.runs, markRun("image "))
	}
	first, last := -1, -1
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		a, z := d.inline(c, font, l)
		if first < 0 {
			first = a
		}
		last = z
	}
	if e, ok := d.links[n]; ok {
		open := n.Pos()
		inside := open + 1
		if n.Kind() == ast.KindImage {
			inside++
		}
		l.pairs = append(l.pairs, delimiterPair{open, inside, e.labelEnd, e.end})
		return open, e.end
	}
	if count > 0 && first >= 0 {
		if font.strike && n.Kind() == ext.KindStrikethrough && first >= 2 && last+2 <= len(d.source) && d.source[first-2:first] == "~~" && d.source[last:last+2] == "~~" {
			count = 2
		}
		if first >= count && last+count <= len(d.source) {
			l.pairs = append(l.pairs, delimiterPair{first - count, first, last, last + count})
			return first - count, last + count
		}
	}
	return first, last
}

func webTarget(raw string, implicitScheme bool) string {
	if strings.ContainsFunc(raw, isTerminalControl) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" || implicitScheme && u.User != nil {
		return ""
	}
	return raw
}
