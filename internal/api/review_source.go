package api

import "time"

// ReviewFile identifies one displayed checkout row. The host admits it again before reading git.
type ReviewFile struct {
	Code string `json:"code"`
	Path string `json:"path"`
	From string `json:"from,omitempty"`
}

type ReviewPageRequest struct {
	AppendTo      string      `json:"appendTo,omitempty"` // preceding capture in the displayed reading
	Target        Target      `json:"target"`
	Kind          string      `json:"kind"`
	Worktree      string      `json:"worktree,omitempty"`
	File          *ReviewFile `json:"file,omitempty"`
	ClippedBefore *bool       `json:"clippedBefore,omitempty"`
	ClippedAfter  *bool       `json:"clippedAfter,omitempty"`
	ScreenText    *string     `json:"screenText,omitempty"`
	Cursor        string      `json:"cursor,omitempty"`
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

type ReviewPage struct {
	Capabilities   []string      `json:"capabilities"`
	ID             string        `json:"id"`
	Session        SessionRef    `json:"session"`
	WorkspaceLabel string        `json:"workspaceLabel,omitempty"`
	TabLabel       string        `json:"tabLabel"`
	CapturedAt     time.Time     `json:"capturedAt"`
	ClippedBefore  bool          `json:"clippedBefore"`
	ClippedAfter   bool          `json:"clippedAfter"`
	Blocks         []ReviewBlock `json:"blocks"`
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
	Session        SessionRef           `json:"session"`
	WorkspaceLabel string               `json:"workspaceLabel,omitempty"`
	TabLabel       string               `json:"tabLabel"`
	Parts          []ReviewSnapshotPart `json:"parts"`
}
