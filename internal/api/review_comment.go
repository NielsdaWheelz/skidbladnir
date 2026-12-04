package api

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"unicode"
)

const ReviewCodeQuoteCapability = "review-code-quote/1"

// Byte is the first UTF-8 byte of a rune in the original numbered block, including StartByte.
// Both ends are inclusive. A blank line occupies its terminating newline.
type ReviewCodePoint struct {
	Block int `json:"block" required:"true"`
	Byte  int `json:"byte" required:"true"`
}

type ReviewCodeQuote struct {
	Open     bool            `json:"open,omitempty"` // Reopen verified live rows with nearby context.
	ID       string          `json:"id"`
	Revision string          `json:"revision"`
	Start    ReviewCodePoint `json:"start" required:"true"`
	End      ReviewCodePoint `json:"end" required:"true"`
	Comment  string          `json:"comment"`
}

// ReviewCodeOrigin keeps only the logical source selector and two positions.
// A receiving device supplies its own live session, epoch and physical pane.
type ReviewCodeOrigin struct {
	Reader       string          `json:"reader"`
	Worktree     string          `json:"worktree,omitempty"`
	WorkspaceCWD string          `json:"workspaceCwd,omitempty"`
	DiffBase     string          `json:"diffBase,omitempty"`
	WorkID       string          `json:"workId,omitempty"`
	Turn         string          `json:"turn,omitempty"`
	Cursor       string          `json:"cursor,omitempty"`
	File         *ReviewFile     `json:"file,omitempty"`
	Checkout     *ReviewCheckout `json:"checkout,omitempty"`
	Start        ReviewCodePoint `json:"start"`
	End          ReviewCodePoint `json:"end"`
}

func (o ReviewCodeOrigin) Request(target Target, epoch string, conversation *ReviewConversation) ReviewPageRequest {
	r := ReviewPageRequest{Target: target, Kind: o.Reader, Worktree: o.Worktree, WorkspaceCWD: o.WorkspaceCWD,
		DiffBase: o.DiffBase, WorkID: o.WorkID, Turn: o.Turn, Cursor: o.Cursor, File: o.File, Checkout: o.Checkout}
	if o.Reader == "workspace-file" || o.Reader == "workspace-diff" || o.Reader == "edits" {
		r.Epoch, r.Conversation = epoch, conversation
		r.Latest = o.Reader == "edits" && o.Cursor == ""
	}
	return r
}

// ReviewCodeFile identifies which part of a native item contains the provider's patch.
type ReviewCodeFile struct {
	StartByte int    `json:"startByte"`
	EndByte   int    `json:"endByte"`
	Path      string `json:"path"`
	OldPath   string `json:"oldPath,omitempty"`
	PlainSide string `json:"plainSide,omitempty"` // A native complete file addition or deletion, without patch markers.
}

type ReviewCodeLine struct {
	Side string `json:"side"`
	Line int    `json:"line"`
}

type PositionedReviewComment struct {
	Offset        int           `json:"offset"`
	End           int           `json:"end"`
	ReviewComment ReviewComment `json:"reviewComment"`
}

type ReviewComment struct {
	ID         string         `json:"id"`
	Workspace  string         `json:"workspace"`
	Repository string         `json:"repository"`
	Source     ReviewSource   `json:"source"`
	Revision   string         `json:"revision"`
	Path       string         `json:"path"`
	OldPath    string         `json:"oldPath,omitempty"`
	Start      ReviewCodeLine `json:"start"`
	End        ReviewCodeLine `json:"end"`
	Excerpt    string         `json:"excerpt" required:"true"`
	Comment    string         `json:"comment"`
}

func (c ReviewCodeQuote) Valid() bool {
	return ValidUUID(c.ID) && ValidSHA256(c.Revision) && c.Start.Block > 0 && c.Start.Byte >= 0 && c.End.Block >= c.Start.Block &&
		c.End.Byte >= 0 && (c.Start.Block < c.End.Block || c.End.Byte >= c.Start.Byte) && validCodeNote(c.Comment)
}

func validCodeNote(note string) bool {
	return strings.TrimSpace(note) != "" && ValidPromptString(note) && PromptTextLength(note) <= 16000
}

func (c ReviewComment) Valid() bool {
	path := func(p string) bool { return fs.ValidPath(p) && p != "." && !strings.ContainsFunc(p, unicode.IsControl) }
	o := c.Source.Code
	if o == nil || o.Reader != "workspace-file" && o.Reader != "workspace-diff" && o.Reader != "diff" && o.Reader != "checkout" && o.Reader != "edits" {
		return false
	}
	if !(ReviewCodeQuote{ID: c.ID, Revision: c.Revision, Start: o.Start, End: o.End, Comment: c.Comment}).Valid() || !filepath.IsAbs(c.Workspace) ||
		c.Repository != "" && !filepath.IsAbs(c.Repository) || !path(c.Path) || c.OldPath != "" && !path(c.OldPath) ||
		c.Start.Line <= 0 || c.End.Line <= 0 || !validCodeNote(c.Comment) || !ValidPromptString(c.Excerpt) || PromptTextLength(c.Excerpt) > 32000 {
		return false
	}
	switch c.Source.Kind {
	case "working-file":
		return c.Start.Side == "file" && c.End.Side == "file" && c.End.Line >= c.Start.Line
	case "diff", "checkout", "item":
		return (c.Start.Side == "old" || c.Start.Side == "new") && (c.End.Side == "old" || c.End.Side == "new") &&
			(c.Start.Side != c.End.Side || c.End.Line >= c.Start.Line) && (c.Source.Kind != "item" || c.Source.Thread != "" && c.Source.Turn != "" && c.Source.Item != "")
	}
	return false
}

func (c ReviewComment) Label() string {
	path := c.Path
	if c.Start.Side == "old" && c.OldPath != "" {
		path = c.OldPath
	}
	if c.Start.Side != c.End.Side {
		return fmt.Sprintf("%s · %s %d → %s %d", path, c.Start.Side, c.Start.Line, c.End.Side, c.End.Line)
	}
	side := ""
	if c.Start.Side != "file" {
		side = c.Start.Side + " "
	}
	if c.Start.Line == c.End.Line {
		return fmt.Sprintf("%s · %sline %d", path, side, c.Start.Line)
	}
	return fmt.Sprintf("%s · %slines %d–%d", path, side, c.Start.Line, c.End.Line)
}

// Prompt emits the same literal evidence for a direct send, a steer or a queued turn.
func (c ReviewComment) Prompt() string {
	lines := []string{c.Label(), "workspace " + c.Workspace}
	if c.Repository != "" {
		lines = append(lines, "repository "+c.Repository)
	}
	scope := []string{c.Source.Kind}
	for _, value := range []string{c.Source.Scope, c.Source.BaseOID, c.Source.Turn, c.Source.Item} {
		if value != "" {
			scope = append(scope, value)
		}
	}
	lines = append(lines, "source "+strings.Join(scope, " "), "revision "+c.Revision)
	if c.OldPath != "" && c.OldPath != c.Path {
		lines = append(lines, c.OldPath+" → "+c.Path)
	}
	count := strings.Count(c.Excerpt, "\n") + 1
	unit := "lines"
	if count == 1 {
		unit = "line"
	}
	lines = append(lines, fmt.Sprintf("excerpt · %d %s", count, unit))
	return strings.Join(append(lines, c.Excerpt, "comment", c.Comment, ""), "\n")
}
