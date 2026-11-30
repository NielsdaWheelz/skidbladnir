package api

import (
	"slices"
	"strings"
	"time"
)

// ReviewFile identifies one displayed checkout row. The host admits it again before reading git.
type ReviewFile struct {
	Code string `json:"code"`
	Path string `json:"path"`
	From string `json:"from,omitempty"`
}

// ReviewCheckout selects a displayed section or one commit in that section.
type ReviewCheckout struct {
	Section string `json:"section"`
	OID     string `json:"oid,omitempty"`
}

func (r ReviewCheckout) Valid() bool {
	switch r.Section {
	case "uncommitted", "behind":
		return r.OID == ""
	case "committed", "pushed":
		return r.OID == "" || (len(r.OID) == 40 || len(r.OID) == 64) && strings.Trim(r.OID, "0123456789abcdef") == ""
	default:
		return false
	}
}

type ReviewPageRequest struct {
	AppendTo      string          `json:"appendTo,omitempty"` // preceding capture in the displayed reading
	Target        Target          `json:"target"`
	Kind          string          `json:"kind"`
	Worktree      string          `json:"worktree,omitempty"`
	File          *ReviewFile     `json:"file,omitempty"`
	Checkout      *ReviewCheckout `json:"checkout,omitempty"`
	ClippedBefore *bool           `json:"clippedBefore,omitempty"`
	ClippedAfter  *bool           `json:"clippedAfter,omitempty"`
	ScreenText    *string         `json:"screenText,omitempty"`
	Cursor        string          `json:"cursor,omitempty"`
}

// A source describes the words as displayed. A stored copy supplies no fork or write authority.
type ReviewSource struct {
	Kind       string `json:"kind"`
	PaneID     string `json:"paneId,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Thread     string `json:"thread,omitempty"`
	Turn       string `json:"turn,omitempty"`
	Item       string `json:"item,omitempty"`
	ItemKind   string `json:"itemKind,omitempty"`
	Cutoff     string `json:"cutoff,omitempty"`
	Worktree   string `json:"worktree,omitempty"`
	BaseOID    string `json:"baseOid,omitempty"` // absent on an unborn branch
	OldPath    string `json:"oldPath,omitempty"`
	NewPath    string `json:"newPath,omitempty"`
	Hunk       string `json:"hunk,omitempty"`
	OldStart   int    `json:"oldStart,omitempty"`
	OldCount   int    `json:"oldCount,omitempty"`
	NewStart   int    `json:"newStart,omitempty"`
	NewCount   int    `json:"newCount,omitempty"`
	AsideID    string `json:"asideId,omitempty"`
	ExchangeID string `json:"exchangeId,omitempty"`
}

type ReviewBlock struct {
	StartByte   int          `json:"startByte,omitempty"` // offset of this visible window in the frozen block
	ID          string       `json:"id"`
	Source      ReviewSource `json:"source"`
	VisibleText string       `json:"visibleText"`
}

// Continues reports whether adjoining windows show consecutive bytes of the same native item.
func (b ReviewBlock) Continues(previous ReviewBlock) bool {
	p, s := previous.Source, b.Source
	return b.StartByte > 0 && b.StartByte == previous.StartByte+len(previous.VisibleText) &&
		s.Kind == "item" && p.Kind == "item" && s.Provider == p.Provider && s.Thread == p.Thread &&
		s.Turn == p.Turn && s.Item == p.Item && s.ItemKind == p.ItemKind
}

type ReviewPage struct {
	Capabilities   []string      `json:"capabilities"`
	ID             string        `json:"id"`
	Session        SessionRef    `json:"session"`
	WorkspaceLabel string        `json:"workspaceLabel,omitempty"`
	TabLabel       string        `json:"tabLabel"`
	CapturedAt     time.Time     `json:"capturedAt"`
	ClippedBefore  bool          `json:"clippedBefore"`
	OmittedBefore  bool          `json:"omittedBefore,omitempty"` // an unrepresentable grapheme separates this window from the preceding one
	ClippedAfter   bool          `json:"clippedAfter"`
	Blocks         []ReviewBlock `json:"blocks"`
	MoreInCapture  bool          `json:"moreInCapture,omitempty"` // the cursor reads another window of these frozen bytes
	NextCursor     string        `json:"nextCursor,omitempty"`
}

type ReviewPart struct {
	PageID    string `json:"pageId"`
	BlockID   string `json:"blockId"`
	StartByte int    `json:"startByte" required:"true"`
	EndByte   int    `json:"endByte" required:"true"`
}

type ReviewExcerptRequest struct {
	Parts []ReviewPart `json:"parts"`
}

type ReviewSnapshotPart struct {
	PageID        string       `json:"pageId"`
	BlockID       string       `json:"blockId"`
	StartByte     int          `json:"startByte" required:"true"`
	EndByte       int          `json:"endByte" required:"true"`
	Source        ReviewSource `json:"source"`
	WindowStart   int          `json:"windowStart" required:"true"`
	WindowText    string       `json:"windowText"`
	ClippedBefore bool         `json:"clippedBefore,omitempty"`
	ClippedAfter  bool         `json:"clippedAfter,omitempty"`
}

// ReviewSnapshot retains each selection's exact byte occurrence in its original block.
type ReviewSnapshot struct {
	Session        SessionRef            `json:"session"`
	WorkspaceLabel string                `json:"workspaceLabel,omitempty"`
	TabLabel       string                `json:"tabLabel"`
	History        *ReviewHistoryContext `json:"history,omitempty"`
	Parts          []ReviewSnapshotPart  `json:"parts"`
}

// ReviewHistoryContext records capture-time labels for the historical confirmation.
type ReviewHistoryContext struct {
	Profile string `json:"profile"`
	Account string `json:"account"`
	CWD     string `json:"cwd"`
}

// SelectionOnly removes optional context from a validated snapshot without changing the original.
func (s ReviewSnapshot) SelectionOnly() ReviewSnapshot {
	s.Parts = slices.Clone(s.Parts)
	for i := range s.Parts {
		p := &s.Parts[i]
		start, end := p.StartByte-p.WindowStart, p.EndByte-p.WindowStart
		p.ClippedBefore = p.ClippedBefore || start != 0
		p.ClippedAfter = p.ClippedAfter || end != len(p.WindowText)
		p.WindowText = p.WindowText[start:end]
		p.WindowStart = p.StartByte
	}
	return s
}

// FitContext accounts for the actual first-keep envelope, including its home session and note.
func (edit ReviewMarkEdit) FitContext() ReviewMarkEdit {
	if edit.Snapshot != nil {
		if data, _ := EncodeJSON(edit); len(data) > RequestBodyLimit {
			snapshot := edit.Snapshot.SelectionOnly()
			edit.Snapshot = &snapshot
		}
	}
	return edit
}
