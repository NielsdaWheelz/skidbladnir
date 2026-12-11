package review

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
)

// CodePage identifies original source bytes independently of sessions, readers and pagination.
func CodePage(page api.ReviewPage, request api.ReviewPageRequest) (api.ReviewPage, error) {
	type evidence struct {
		Source api.ReviewSource
		Start  int
		Text   string
		Files  []api.ReviewCodeFile `json:",omitempty"`
	}
	var patches []evidence
	ordinal := 0
	for i := range page.Blocks {
		b := &page.Blocks[i]
		if b.CodeUnavailable {
			continue
		}
		s := b.Source
		switch {
		case s.Kind == "workspace-file" && len(page.Blocks) == 1 && b.StartByte == 0 && page.FilePreview != nil && page.FilePreview.SourceText:
			page.CodeRevision = page.FilePreview.Revision
		case (s.Kind == "diff" || s.Kind == "checkout") && (s.NewPath != "" || s.OldPath != "") && (s.Hunk != "" || strings.Contains(b.VisibleText, "@@ -")),
			s.Kind == "item" && b.Sealed && len(b.CodeFiles) > 0 && page.CodeWorkspace != "":
			// A new writer or a later journal cutoff does not change a retained item's code.
			s.Cutoff, s.PaneID = "", ""
			if s.Thread == "" && s.NativeThread != "" {
				s.Thread = s.NativeThread
			}
			patches = append(patches, evidence{s, b.StartByte, b.VisibleText, b.CodeFiles})
		default:
			continue
		}
		ordinal++
		b.CodeIndex = ordinal
	}
	if len(patches) > 0 {
		bytes, err := api.EncodeJSON(struct {
			Kind, Base, Work, Turn string
			Section                *api.ReviewCheckout
			Patches                []evidence
		}{request.Kind, request.DiffBase, request.WorkID, request.Turn, request.Checkout, patches})
		if err != nil {
			return api.ReviewPage{}, err
		}
		sum := sha256.Sum256(bytes)
		page.CodeRevision = hex.EncodeToString(sum[:])
	}
	if request.CodeQuote == nil {
		return page, nil
	}
	comment, err := CaptureCode(page, request, *request.CodeQuote)
	if err != nil {
		return api.ReviewPage{}, err
	}
	if request.CodeQuote.Open {
		page.Blocks = nearbyCode(page.Blocks, *request.CodeQuote)
	} else {
		page.Blocks = []api.ReviewBlock{}
	}
	page.ReviewComment = &comment
	return page, nil
}

// CodeLineBytes gives a reader the selectable rows of its current display
// window using the very same hunk and native-file boundaries as capture.
func CodeLineBytes(block api.ReviewBlock, workspace string, clipped bool) []int {
	var lines []int
	if block.CodeIndex == 0 {
		return lines
	}
	page := api.ReviewPage{CodeWorkspace: workspace}
	_ = eachCodeRow(block, page, clipped, func(row codeRow, marker string) error {
		offset := row.begin - block.StartByte
		if marker == "" && (offset > 0 || block.StartByte == 0) {
			lines = append(lines, offset)
		}
		return nil
	})
	return lines
}

type codeRow struct {
	source        api.ReviewSource
	path, oldPath string
	point         api.ReviewCodeLine
	text          string
	begin, end    int // occupied bytes including the terminating newline
}

// CaptureCode normalizes the whole lines of one already indexed source page.
// A loaded window may start after the first code block.
func CaptureCode(page api.ReviewPage, req api.ReviewPageRequest, q api.ReviewCodeQuote) (api.ReviewComment, error) {
	var comment api.ReviewComment
	if q.Revision != page.CodeRevision || page.CodeRevision == "" {
		return comment, ErrStale
	}
	if !q.Valid() {
		return comment, ErrInvalid
	}
	workspace := page.WorkspaceCWD
	if workspace == "" {
		workspace = page.CodeWorkspace
	}
	if workspace == "" {
		workspace = req.Worktree
	}
	if workspace == "" {
		return comment, ErrStale
	}
	var excerpt strings.Builder
	var first, last bool
	var startLine, endLine api.ReviewCodePoint
	var gaps []string
	for i, b := range page.Blocks {
		if b.CodeIndex < q.Start.Block || b.CodeIndex > q.End.Block {
			continue
		}
		for _, p := range []api.ReviewCodePoint{q.Start, q.End} {
			if p.Block != b.CodeIndex {
				continue
			}
			at := p.Byte - b.StartByte
			if at < 0 || at >= len(b.VisibleText) || !utf8.RuneStart(b.VisibleText[at]) {
				return comment, ErrInvalid
			}
		}
		err := eachCodeRow(b, page, i == len(page.Blocks)-1 && page.ClippedAfter, func(row codeRow, header string) error {
			if last {
				return nil
			}
			if header != "" {
				if first {
					gaps = append(gaps, header)
				}
				return nil
			}
			inside := func(p api.ReviewCodePoint) bool {
				return p.Block == b.CodeIndex && row.begin <= p.Byte && p.Byte < row.end
			}
			if !first {
				if !inside(q.Start) {
					return nil
				}
				first = true
				startLine = api.ReviewCodePoint{Block: b.CodeIndex, Byte: row.begin}
				repo := page.CodeRepository
				if repo == "" {
					repo = row.source.Worktree
				}
				comment = api.ReviewComment{ID: q.ID, Workspace: workspace, Repository: repo, Source: row.source, Revision: q.Revision, Path: row.path, OldPath: row.oldPath, Start: row.point, Comment: q.Comment}
			} else {
				if row.path != comment.Path || row.oldPath != comment.OldPath || row.source != comment.Source {
					return ErrInvalid
				}
				excerpt.WriteByte('\n')
				for _, marker := range gaps {
					excerpt.WriteString(marker)
					excerpt.WriteByte('\n')
				}
				gaps = gaps[:0]
			}
			excerpt.WriteString(row.text)
			if excerpt.Len() > 4*32000 {
				return ErrOversize
			}
			if inside(q.End) {
				comment.End = row.point
				endLine = api.ReviewCodePoint{Block: b.CodeIndex, Byte: row.begin}
				last = true
			}
			return nil
		})
		if err != nil {
			return comment, err
		}
	}
	if !first || !last {
		return comment, ErrInvalid
	}
	origin := &api.ReviewCodeOrigin{Reader: req.Kind, Worktree: req.Worktree, WorkspaceCWD: req.WorkspaceCWD, DiffBase: req.DiffBase,
		WorkID: req.WorkID, Turn: req.Turn, File: req.File, Checkout: req.Checkout, Start: startLine, End: endLine}
	if req.Kind == "edits" {
		origin.Cursor = req.Cursor
	}
	comment.Source.Code = origin
	comment.Excerpt = excerpt.String()
	if api.PromptTextLength(comment.Excerpt) > 32000 {
		return comment, ErrOversize
	}
	if !comment.Valid() {
		return comment, ErrInvalid
	}
	return comment, nil
}

// nearbyCode returns the live source with one complete context line on either side
// when it fits. Retain original byte positions so the reader can highlight it.
func nearbyCode(blocks []api.ReviewBlock, q api.ReviewCodeQuote) []api.ReviewBlock {
	var result []api.ReviewBlock
	for _, b := range blocks {
		if b.CodeIndex < q.Start.Block || b.CodeIndex > q.End.Block {
			continue
		}
		text := b.VisibleText
		start, end := 0, len(text)
		if b.CodeIndex == q.Start.Block {
			at := q.Start.Byte - b.StartByte
			start = strings.LastIndexByte(text[:at], '\n') + 1
			if start > 0 {
				before := strings.LastIndexByte(text[:start-1], '\n') + 1
				if start-before <= 2048 {
					start = before
				}
			}
		}
		if b.CodeIndex == q.End.Block {
			at := q.End.Byte - b.StartByte
			if newline := strings.IndexByte(text[at:], '\n'); newline >= 0 {
				end = at + newline + 1
				next := strings.IndexByte(text[end:], '\n')
				if next < 0 {
					next = len(text) - end
				} else {
					next++
				}
				if next <= 2048 {
					end += next
				}
			}
		}
		b.StartByte += start
		b.VisibleText = text[start:end]
		result = append(result, b)
	}
	return result
}

func codePath(path, directory, root string) string {
	if path == "" || root == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		if directory == "" {
			return ""
		}
		path = filepath.Join(directory, path)
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// Walk the projected source. Only hunk body lines advance Git coordinates.
// Native stdout and path headers between patches never acquire line numbers.
func eachCodeRow(b api.ReviewBlock, page api.ReviewPage, clipped bool, visit func(codeRow, string) error) error {
	s := b.Source
	files := b.CodeFiles
	if s.Kind != "item" {
		side := ""
		if s.Kind == "workspace-file" {
			s.Kind = "working-file"
			side = "file"
		}
		path := s.NewPath
		if path == "" {
			path = s.OldPath
		}
		files = []api.ReviewCodeFile{{StartByte: b.StartByte, EndByte: b.StartByte + len(b.VisibleText), Path: path, OldPath: s.OldPath, PlainSide: side}}
	}
	s.Cutoff, s.PaneID = "", ""
	if s.Thread == "" && s.NativeThread != "" {
		s.Thread = s.NativeThread
	}
	s.Hunk = ""
	s.OldStart, s.OldCount, s.NewStart, s.NewCount = 0, 0, 0, 0
	s.OldPath, s.NewPath = "", ""
	for _, f := range files {
		start, end := f.StartByte-b.StartByte, f.EndByte-b.StartByte
		// An arbitrary worker page may begin within a line or a prior hunk. It has no logical origin.
		if start < 0 || start >= len(b.VisibleText) || end <= start {
			continue
		}
		partial := end > len(b.VisibleText) || clipped && end == len(b.VisibleText)
		end = min(end, len(b.VisibleText))
		directory := s.Worktree
		if directory == "" {
			directory = page.WorkspaceCWD
		}
		if directory == "" {
			directory = page.CodeWorkspace
		}
		root := page.CodeRepository
		if root == "" {
			root = directory
		}
		path, oldPath := codePath(f.Path, directory, root), codePath(f.OldPath, directory, root)
		if path == "" || f.OldPath != "" && oldPath == "" {
			continue
		}
		if oldPath == path {
			oldPath = ""
		}
		old, oldCount, next, newCount := 0, 0, 0, 0
		fileno := 0
		for piece := range strings.SplitAfterSeq(b.VisibleText[start:end], "\n") {
			if piece == "" {
				continue
			}
			from := start + b.StartByte
			start += len(piece)
			if partial && start == end && !strings.HasSuffix(piece, "\n") {
				break
			}
			line := strings.TrimSuffix(piece, "\n")
			var point api.ReviewCodeLine
			if f.PlainSide != "" {
				fileno++
				point = api.ReviewCodeLine{Side: f.PlainSide, Line: fileno}
			} else if a, ac, n, nc, ok := checkout.HunkRange(line); ok {
				old, oldCount, next, newCount = a, ac, n, nc
				if err := visit(codeRow{}, line); err != nil {
					return err
				}
				continue
			} else if len(line) > 0 && line[0] == '-' && oldCount > 0 {
				point = api.ReviewCodeLine{Side: "old", Line: old}
				old++
				oldCount--
			} else if len(line) > 0 && line[0] == '+' && newCount > 0 {
				point = api.ReviewCodeLine{Side: "new", Line: next}
				next++
				newCount--
			} else if (line == "" || line[0] == ' ') && oldCount > 0 && newCount > 0 {
				point = api.ReviewCodeLine{Side: "new", Line: next}
				next++
				newCount--
				old++
				oldCount--
			} else {
				if strings.HasPrefix(line, "\\ ") {
					if err := visit(codeRow{}, line); err != nil {
						return err
					}
				} else {
					oldCount, newCount = 0, 0
				}
				continue
			}
			if err := visit(codeRow{s, path, oldPath, point, line, from, start + b.StartByte}, ""); err != nil {
				return err
			}
		}
	}
	return nil
}
