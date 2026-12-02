package api

import (
	"strings"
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
	Latest       bool                `json:"latest,omitempty"`
	Conversation *ReviewConversation `json:"conversation,omitempty"`
	Seek         *ReviewSeek         `json:"seek,omitempty"`
	Since        string              `json:"since,omitempty"`
	Target       Target              `json:"target"`
	Kind         string              `json:"kind"`
	Worktree     string              `json:"worktree,omitempty"`
	File         *ReviewFile         `json:"file,omitempty"`
	Checkout     *ReviewCheckout     `json:"checkout,omitempty"`
	Cursor       string              `json:"cursor,omitempty"`
}

// ReviewConversation identifies a provider conversation independent of its live pane.
type ReviewConversation struct {
	Provider string `json:"provider"`
	Account  string `json:"account"`
	Thread   string `json:"thread"`
}

// MatchesAccount treats provider names as labels and account scope as identity.
// The worker verifies Thread independently against its native conversation.
func (c ReviewConversation) MatchesAccount(provider, account string) bool {
	return strings.EqualFold(c.Provider, provider) && c.Account == account
}

// ReviewAnchor addresses selected bytes in one finished visible item. During
// capture, Text is the viewer's observed range. A saved anchor has PrefixDigest.
type ReviewAnchor struct {
	Source       ReviewSource `json:"source"`
	StartByte    int          `json:"startByte"`
	EndByte      int          `json:"endByte"`
	PrefixDigest string       `json:"prefixDigest,omitempty"`
	Text         string       `json:"text,omitempty"`
}

type ReviewCitation struct {
	ID    string         `json:"id"`
	Text  string         `json:"text"`
	Parts []ReviewAnchor `json:"parts"`
	Route SessionRef     `json:"route"`
}

type ReviewSeek struct {
	Seal         bool           `json:"seal,omitempty"`
	Parts        []ReviewAnchor `json:"parts"`
	Continuation string         `json:"continuation,omitempty"`
	Cancel       bool           `json:"cancel,omitempty"`
}

type ReviewInteraction struct {
	ID           string `json:"id"`
	Kind         string `json:"kind"`
	Message      string `json:"message"`
	Instructions string `json:"instructions,omitempty"`
}

// A source describes the words as displayed. A stored copy supplies no fork or write authority.
type ReviewSource struct {
	Kind       string `json:"kind"`
	PaneID     string `json:"paneId,omitempty"`
	Scope      string `json:"scope,omitempty"`
	Provider   string `json:"provider,omitempty"`
	Thread     string `json:"thread,omitempty"`
	Account    string `json:"account,omitempty"`
	Projection int    `json:"projection,omitempty"`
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
	Sealed      bool         `json:"sealed,omitempty"`
	MoreInItem  bool         `json:"moreInItem,omitempty"`
}

// Continues reports whether adjoining windows show consecutive bytes of the same native item.
func (b ReviewBlock) Continues(previous ReviewBlock) bool {
	p, s := previous.Source, b.Source
	return b.StartByte > 0 && b.StartByte == previous.StartByte+len(previous.VisibleText) &&
		s.Kind == "item" && p.Kind == "item" && s.Provider == p.Provider && s.Thread == p.Thread &&
		s.Account == p.Account && s.Projection == p.Projection &&
		s.Turn == p.Turn && s.Item == p.Item && s.ItemKind == p.ItemKind
}

type ReviewPage struct {
	Target         *ReviewTarget       `json:"target,omitempty"`
	Conversation   *ReviewConversation `json:"conversation,omitempty"`
	OlderCursor    string              `json:"olderCursor,omitempty"`
	NewerCursor    string              `json:"newerCursor,omitempty"`
	Epoch          string              `json:"epoch,omitempty"`
	Revision       string              `json:"revision,omitempty"`
	Reset          bool                `json:"reset,omitempty"`
	Unchanged      bool                `json:"unchanged,omitempty"`
	CurrentRoot    string              `json:"currentRoot,omitempty"`
	Model          string              `json:"model,omitempty"`
	Activity       string              `json:"activity,omitempty"`
	Modes          []string            `json:"modes,omitempty"`
	EditorRevision int64               `json:"editorRevision,omitempty"`
	Editor         *ReviewEditor       `json:"editor,omitempty"`
	Interaction    *ReviewInteraction  `json:"interaction,omitempty"`
	SeekState      string              `json:"seekState,omitempty"`
	Continuation   string              `json:"continuation,omitempty"`
	Citation       *ReviewCitation     `json:"citation,omitempty"`
	Capabilities   []string            `json:"capabilities"`
	Session        SessionRef          `json:"session"`
	WorkspaceLabel string              `json:"workspaceLabel,omitempty"`
	TabLabel       string              `json:"tabLabel"`
	ClippedBefore  bool                `json:"clippedBefore"`
	OmittedBefore  bool                `json:"omittedBefore,omitempty"` // an unrepresentable grapheme separates this window from the preceding one
	ClippedAfter   bool                `json:"clippedAfter"`
	Blocks         []ReviewBlock       `json:"blocks"`
}
