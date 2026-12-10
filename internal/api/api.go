// Package api declares the gateway's json documents and the vocabulary they carry:
// managed terminal status, name mode, recovery and account quota, with
// the host's copy of status and recovery. It is the one shape the gateway encodes and go
// clients decode. A struct's field order is its key order on the wire; instants are UTC.
// Producers own the values' invariants; consumers decode tolerantly and check only what
// they branch on (see cross-cutting invariants in docs/architecture.md).
// pressure.Snapshot and workdir's Listing and SearchResult are declared by their producers.
package api

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
)

// Machine names the answering gateway; a client compares Handle with the machine it addressed.
type Machine struct {
	Handle         string `json:"handle"`
	Platform       string `json:"platform"`
	BranchProtocol int    `json:"branchProtocol"`
}

// Clients opt into independent activity, interaction and notice on stock screens.
const StatusProtocolHeader = "Skidbladnir-Status-Protocol"
const ScreenStatusProtocol = "screen/2"

type LaunchMode string

const (
	LaunchNative  LaunchMode = "native"
	LaunchManaged LaunchMode = "managed"
)

const WorkspacePlacementUnavailable = "workspace_placement_unavailable"

type WorkspacePlacement string

const (
	PlacementFolder   WorkspacePlacement = "folder"
	PlacementScratch  WorkspacePlacement = "scratch"
	PlacementWorktree WorkspacePlacement = "worktree"
)

type Profile struct {
	ExtraDirectories    map[LaunchMode]ExtraDirectoryCapability `json:"extraDirectories,omitempty"`
	Access              map[LaunchMode]LaunchAccess             `json:"access,omitempty"`
	Placements          map[LaunchMode][]WorkspacePlacement     `json:"placements,omitempty"`
	Unavailable         map[LaunchMode]string                   `json:"unavailable,omitempty"`
	Interfaces          []LaunchMode                            `json:"interfaces"`
	NativeAssignment    bool                                    `json:"nativeAssignment,omitempty"`
	AccountScope        string                                  `json:"accountScope,omitempty"`
	ManagedAccountScope string                                  `json:"managedAccountScope,omitempty"`
	Key                 string                                  `json:"key"`
	Label               string                                  `json:"label"`
	Provider            string                                  `json:"provider,omitempty"`
}

// RetainedAccountScope selects the provider scope used by the managed picker.
func (profile Profile) RetainedAccountScope() string {
	if profile.ManagedAccountScope != "" {
		return profile.ManagedAccountScope
	}
	return profile.AccountScope
}

func (mode LaunchMode) Valid() bool { return mode == LaunchNative || mode == LaunchManaged }

func (profile Profile) Supports(mode LaunchMode) bool {
	return slices.Contains(profile.Interfaces, mode)
}

func ProfileUnavailableText(reason string) string {
	switch reason {
	case "enrollment_missing":
		return "agy enrollment is missing on this machine"
	case "enrollment_mismatch":
		return "the local agy enrollment differs from the fleet account"
	case "executable_unavailable":
		return "stock agy or its launch path is unavailable on this machine"
	case "observer_conflict":
		return "the native agy observer conflicts with local status line settings"
	case "observer_unavailable":
		return "the native agy observer is unavailable; repair it and run skid apply"
	case "worker_unavailable":
		return "the packaged managed agy worker could not be verified"
	case "settings_missing":
		return "managed agy settings are missing on this machine"
	case "settings_invalid", "subscriber_funding_unverified", "unsupported_grant":
		return "managed agy requires personal oauth, credits off, sandboxing and review-required tools"
	case WorkspacePlacementUnavailable:
		return "choose an existing folder"
	case "workspace_untrusted":
		return "approve the exact workspace on the execution host before starting managed agy"
	case "sign_in_required":
		return "sign in to stock agy as the owner on the execution host"
	case "account_unverified":
		return "unattended agy requires a verified subscriber on the live connection"
	default:
		return ""
	}
}

// RawPane binds an outer workspace pane to a shell that Skid has owned since birth.
// TerminalGrid is the selected raw pane's visible tmux screen. Wrapped rows
// continue on the following row without a newline.
type TerminalGrid struct {
	Generation string   `json:"generation"`
	Rows       []string `json:"rows"`
	Wrapped    []bool   `json:"wrapped"`
}

type RawPane struct {
	PaneID      string `json:"paneId"`
	Generation  string `json:"generation"`
	WindowID    string `json:"windowId"`
	WindowIndex int    `json:"windowIndex"`
	PaneIndex   int    `json:"paneIndex"`
	CWD         string `json:"cwd"`
	Command     string `json:"command"` // tmux's pane_current_command
	// Foreground names the program holding the pane's tty, or "" while the
	// pane's shell holds it at its prompt (docs/desktop-bar.md §6.4).
	// ForegroundUnknown marks a sample with no readable foreground group leader.
	// Foreground is then "".
	Foreground        string `json:"foreground,omitempty"`
	ForegroundUnknown bool   `json:"foregroundUnknown,omitempty"`
}

// SessionOpen names the row's surface. Opening it requires a fresh gateway check.
type SessionOpen struct {
	Kind       string  `json:"kind"`
	Target     *Target `json:"target,omitempty"`
	PaneID     string  `json:"paneId,omitempty"`
	Generation string  `json:"generation,omitempty"`
}

type Session struct {
	Open             SessionOpen    `json:"open"`
	RawPanes         []RawPane      `json:"rawPanes,omitempty"`
	TerminalStatus   TerminalStatus `json:"terminalStatus"`
	TmuxID           string         `json:"tmuxId"`
	ActivePaneID     string         `json:"activePaneId"`
	TmuxName         string         `json:"tmuxName"`
	NameMode         NameMode       `json:"nameMode"`
	IdentityToken    string         `json:"identityToken"`
	Character        Character      `json:"character"`
	LaunchProfile    string         `json:"launchProfile,omitempty"`
	Agent            *Agent         `json:"agent,omitempty"`
	Connection       *Connection    `json:"connection,omitempty"`
	Objective        string         `json:"objective,omitempty"`
	Group            string         `json:"group,omitempty"`
	Parent           *SessionRef    `json:"parent,omitempty"`
	ParentRevision   string         `json:"parentRevision,omitempty"`
	ParentUnresolved bool           `json:"parentUnresolved,omitempty"`
	Previous         []SessionRef   `json:"previous,omitempty"`
	CWD              string         `json:"cwd,omitempty"`
	AttachedClients  int            `json:"attachedClients"`
	// Imported panes report their foreground here. Owned panes report it on RawPane.
	// ForegroundUnknown marks a sample with no readable foreground group leader
	// or a pane the sample did not observe. Foreground is then "".
	Foreground        string `json:"foreground,omitempty"`
	ForegroundUnknown bool   `json:"foregroundUnknown,omitempty"`

	// Status is the host's copy of TerminalStatus, PresentStatus, for the phone; go clients
	// render it themselves.
	Status StatusPresentation `json:"status"`
}

// WithoutObservation retains terminal placement when there is no current read.
func (s Session) WithoutObservation() Session {
	s.TerminalStatus = UnknownStatus(ReasonObservationMissing)
	s.Status = PresentStatus(s.TerminalStatus, false, s.Open, time.Time{})
	s.Agent, s.Connection = nil, nil
	s.Foreground, s.ForegroundUnknown = "", true
	s.RawPanes = slices.Clone(s.RawPanes)
	for i := range s.RawPanes {
		s.RawPanes[i].Foreground, s.RawPanes[i].ForegroundUnknown = "", true
	}
	return s
}

type NameMode string

const (
	NameAutomatic NameMode = "automatic"
	NameManual    NameMode = "manual"
)

type Character struct {
	Key         string `json:"key"`
	DisplayName string `json:"displayName"`
}

// Agent identifies the qualified agent of a session and its observed selection.
type Agent struct {
	SessionProtocol string `json:"sessionProtocol,omitempty"`
	PaneID          string `json:"paneId"`
	StartIdentity   string `json:"startIdentity"`
	Provider        string `json:"provider"`
	PID             int64  `json:"pid"`
	Profile         string `json:"profile,omitempty"`
	Label           string `json:"label,omitempty"` // Profile's configured label

	Selection sessionselection.Selection `json:"selection"`
}

type Connection struct {
	Transport string `json:"transport"`
	ID        string `json:"id,omitempty"`
}

// ObservedSession answers session and shell creation.
type ObservedSession struct {
	ObservedAt time.Time `json:"observedAt"`
	Session    Session   `json:"session"`
}

// Inspect answers terminal/inspect. Diagnostics are present only when explained.
type Inspect struct {
	Agent          *Agent          `json:"agent,omitempty"`
	Review         *ReviewControls `json:"review,omitempty"`
	TerminalStatus TerminalStatus  `json:"terminalStatus"`
	Diagnostics    *Diagnostics    `json:"diagnostics,omitempty"`
}

// Diagnostics identify the source of the inspect sample. Rules is never null.
type Diagnostics struct {
	Rules []string `json:"rules"`
}

const MaximumTerminalTextBytes = 32 << 10

func ValidTerminalText(text string) bool {
	return text != "" && len(text) <= MaximumTerminalTextBytes && utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

func ValidTerminalReadLimit(n int) bool { return n >= 1 && n <= 32<<10 }

func ValidTerminalKeyCount(n int) bool { return n >= 1 && n <= 16 }

type ReadResult struct {
	Text      string `json:"text"`
	Source    string `json:"source"`
	Scope     string `json:"scope"`
	Truncated bool   `json:"truncated"`
}

// EncodeWithin returns the framed read's JSON without its newline. The limit includes
// that newline. The envelope publishes the read once, bare or in the CLI success result.
func (r ReadResult) EncodeWithin(limit int, envelope func(ReadResult) any) []byte {
	encode := func() []byte {
		data, _ := EncodeJSON(envelope(r)) // both read envelopes contain only strings and booleans
		return data
	}
	encoded := encode()
	if len(encoded)+1 <= limit || r.Text == "" {
		return encoded
	}
	// Oversize reads drop at least one rune, even when true saves a byte.
	runes := []rune(r.Text)[1:]
	r.Text, r.Truncated = "", true
	room := limit - len(encode()) - 1
	quoted, _ := EncodeJSON(string(runes))
	remaining := string(quoted[1 : len(quoted)-1])
	// Go's JSON encoder uses Go-compatible string escapes. Skip one encoded character per rune.
	for len(remaining) > room && len(runes) > 0 {
		_, _, remaining, _ = strconv.UnquoteChar(remaining, '"')
		runes = runes[1:]
	}
	r.Text = string(runes)
	return encode()
}

type WriteResult struct {
	Method  string `json:"method"`
	Outcome string `json:"outcome"`
}

type CloseResult struct {
	Interrupt string `json:"interrupt"`
	Terminal  string `json:"terminal"`
}

type TerminalContext struct {
	ObservedAt time.Time     `json:"observedAt"`
	CWD        string        `json:"cwd,omitempty"`
	Agent      *ContextAgent `json:"agent,omitempty"`
	Connection *Connection   `json:"connection,omitempty"`
}

type ContextAgent struct {
	Provider string `json:"provider"`
	Profile  string `json:"profile,omitempty"`
	Label    string `json:"label,omitempty"` // Profile's configured label
}

// QuotaWindow is one account quota window.
type QuotaWindow struct {
	UsedPercent float64    `json:"usedPercent"`
	ResetsAt    *time.Time `json:"resetsAt,omitempty"`
}

// QuotaReport is a Codex account's native quota observation.
type QuotaReport struct {
	ReportedAt     time.Time    `json:"reportedAt"`
	FiveHour       *QuotaWindow `json:"fiveHour,omitempty"`
	SevenDay       *QuotaWindow `json:"sevenDay,omitempty"`
	Seat           string       `json:"seat,omitempty"`
	AccountLabel   string       `json:"accountLabel,omitempty"`
	WorkspaceLabel string       `json:"workspaceLabel,omitempty"`
	Plan           string       `json:"plan,omitempty"`
	Meters         []QuotaMeter `json:"meters,omitempty"`
	BankedCount    *int         `json:"bankedCount,omitempty"`
	Grants         []QuotaGrant `json:"grants"` // null when detail rows are unavailable
}

// Error is every gateway error envelope. Dispatch not_sent: no effect happened; unknown: an
// effect may have happened, never replay; absent: the client infers. Target names a created
// terminal whose creation follow-up failed.
type Error struct {
	ActionID string  `json:"actionId,omitempty"`
	Reason   string  `json:"reason,omitempty"`
	Target   *Target `json:"target,omitempty"`
	Dispatch string  `json:"dispatch,omitempty"`
	Code     string  `json:"code"`
	Message  string  `json:"message"`
}

type Target struct {
	ConversationID string `json:"conversationId,omitempty"`
	TmuxID         string `json:"tmuxId"`
	IdentityToken  string `json:"identityToken"`
	PaneID         string `json:"paneId"`
	Root           string `json:"root,omitempty"`
}

// CompareSessionAddresses orders terminal slots first, then managed conversations.
func CompareSessionAddresses(a, b Target) int {
	if a.ConversationID != "" || b.ConversationID != "" {
		return strings.Compare(a.ConversationID, b.ConversationID)
	}
	return CompareTerminalIDs(a.TmuxID, b.TmuxID)
}

// CompareTerminalIDs compares ids of the same kind by number, then by spelling.
func CompareTerminalIDs(a, b string) int {
	if len(a) < 2 || len(b) < 2 {
		return strings.Compare(a, b)
	}
	left := strings.TrimLeft(a[1:], "0")
	right := strings.TrimLeft(b[1:], "0")
	return cmp.Or(cmp.Compare(len(left), len(right)), strings.Compare(left, right), strings.Compare(a, b))
}
