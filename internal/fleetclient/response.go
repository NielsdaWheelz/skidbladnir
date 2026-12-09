package fleetclient

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
	"github.com/NielsdaWheelz/skidbladnir/internal/group"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

type Agent struct {
	PID           int64  `json:"pid"`
	StartIdentity string `json:"startIdentity"`
	Provider      string `json:"provider"`
	Profile       string `json:"profile,omitempty"`
	Label         string `json:"-"` // the host's configured label for Profile

}
type ExecutionContext struct {
	Kind    string            `json:"kind"`
	Machine string            `json:"machine,omitempty"`
	Label   string            `json:"label,omitempty"`
	CWD     string            `json:"cwd,omitempty"`
	Agent   *api.ContextAgent `json:"agent,omitempty"`
}
type Session struct {
	Surface          api.RecoverySurface   `json:"surface,omitempty"`
	Slot             *api.RecoverySlotRef  `json:"slot,omitempty"`
	Readiness        api.RecoveryReadiness `json:"readiness,omitempty"`
	Scope            *api.RecoveryScope    `json:"scope,omitempty"`
	Family           *api.CurrentFamily    `json:"-"`
	unqualifiedAgent bool
	LiveTargets      []api.LiveTarget   `json:"liveTargets,omitempty"`
	Open             api.SessionOpen    `json:"open"`
	TerminalStatus   api.TerminalStatus `json:"terminalStatus"`
	ActivePaneID     string             `json:"activePaneId"`
	RawPanes         []api.RawPane      `json:"rawPanes,omitempty"`
	Name             string             `json:"name"`
	NameMode         string             `json:"nameMode"`
	TerminalHandle   string             `json:"terminalHandle"`
	Ref              Ref                `json:"ref"`
	CWD              string             `json:"cwd,omitempty"`
	ActiveCommand    string             `json:"activeCommand,omitempty"`
	Parent           *api.SessionRef    `json:"parent,omitempty"`
	Previous         []api.SessionRef   `json:"-"`
	ParentUnresolved bool               `json:"parentUnresolved,omitempty"`
	Revision         string             `json:"parentRevision,omitempty"`
	LaunchProfile    string             `json:"launchProfile,omitempty"`
	AttachedClients  int                `json:"attachedClients"`
	Agent            *Agent             `json:"agent,omitempty"`
	Connection       *api.Connection    `json:"connection,omitempty"`
	Execution        *ExecutionContext  `json:"execution,omitempty"`
	Group            group.Label        `json:"group,omitzero"`

	Selection sessionselection.Selection `json:"-"`

	ManagedCloseUnqualified bool `json:"managedCloseUnqualified,omitempty"`
}

type RecoveryCounts struct {
	Chats       int `json:"chats"`
	Shells      int `json:"shells"`
	Terminals   int `json:"terminals"`
	Outstanding int `json:"outstanding"`
}

func (p Peer) CurrentCounts() RecoveryCounts {
	c := RecoveryCounts{Outstanding: len(p.Pending)}
	for _, s := range p.Sessions {
		switch s.Surface {
		case api.RecoveryChat:
			c.Chats++
		case api.RecoveryShell:
			c.Shells++
		case api.RecoveryTerminal:
			c.Terminals++
		}
	}
	return c
}

type Peer struct {
	Pending             []api.CurrentRow      `json:"pending,omitempty"`
	Current             *api.CurrentRevision  `json:"current,omitempty"`
	LifecycleAuthority  *api.HostCapabilities `json:"lifecycleAuthority,omitempty"`
	TerminalUnavailable bool                  `json:"terminalUnavailable,omitempty"`
	Label               string                `json:"label"`
	Machine             string                `json:"machine"`
	OK                  bool                  `json:"ok"`
	ObservedAt          time.Time             `json:"observedAt"`
	ReceivedAt          time.Time             `json:"-"`
	Profiles            []api.Profile         `json:"profiles"`
	Sessions            []Session             `json:"sessions"` // stable numeric tmux id order
	Recovery            *api.Recovery         `json:"recovery,omitempty"`
	Error               *Failure              `json:"error,omitempty"`
}

// A failed peer can retain a stale desktop snapshot. Only an accepted
// observation publishes its time, profiles, sessions and recovery.
func (p Peer) MarshalJSON() ([]byte, error) {
	if p.OK {
		type observed Peer
		p.Error = nil
		if p.Current == nil {
			return json.Marshal(observed(p))
		}
		return json.Marshal(struct {
			observed
			Counts RecoveryCounts `json:"counts"`
		}{observed(p), p.CurrentCounts()})
	}
	return json.Marshal(struct {
		Label   string   `json:"label"`
		Machine string   `json:"machine"`
		OK      bool     `json:"ok"`
		Error   *Failure `json:"error"`
	}{p.Label, p.Machine, false, p.Error})
}

type Inventory struct {
	Partial bool   `json:"partial"`
	Peers   []Peer `json:"peers"`
}
type ObservedSession struct {
	ManagedError *Failure     `json:"managedError,omitempty"`
	Managed      *ManagedView `json:"managed,omitempty"`
	Label        string       `json:"label"`
	Machine      string       `json:"machine"`
	ObservedAt   string       `json:"observedAt"`
	Session      Session      `json:"session"`
	// Diagnostics explain Session.TerminalStatus; only info --explain has them.
	Diagnostics *api.Diagnostics `json:"diagnostics,omitempty"`
}

// StartResult keeps creation and optional terminal input as independent facts.
type StartResult struct {
	NativeArchiveRestored bool                         `json:"nativeArchiveRestored,omitempty"`
	LaunchID              string                       `json:"launchId,omitempty"`
	LaunchReason          string                       `json:"launchReason,omitempty"`
	InspectionRef         Ref                          `json:"inspectionRef,omitzero"`
	InputID               string                       `json:"inputId,omitempty"`
	Input                 *api.ReviewReceipt           `json:"input,omitempty"`
	FirstInput            *api.NativeFirstInputReceipt `json:"firstInput,omitempty"`
	Label                 string                       `json:"label"`
	Machine               string                       `json:"machine"`
	Creation              string                       `json:"creation"`
	Prompt                string                       `json:"prompt"`
	Task                  string                       `json:"task,omitempty"`               // a delegated task's state at the parent gateway
	NativeTaskAdmitted    bool                         `json:"nativeTaskAdmitted,omitempty"` // durable native task and confirmed child birth
	ReplyAddressIncluded  *bool                        `json:"replyAddressIncluded,omitempty"`
	Target                Ref                          `json:"target,omitzero"`
	Handle                string                       `json:"handle,omitempty"`
	Terminal              *ObservedSession             `json:"terminal,omitempty"`
	Failure               *Failure                     `json:"failure,omitempty"`
	AdmissionFailure      *Failure                     `json:"admissionFailure,omitempty"`
}

type GroupResult struct {
	Group string `json:"group"`
}

type WaitResult struct {
	Outcome        string              `json:"outcome"`
	Target         Ref                 `json:"target"`
	TerminalStatus *api.TerminalStatus `json:"terminalStatus,omitempty"`
}

func knownProfileProvider(provider string) bool {
	return provider == "" || provider == "Codex" || provider == "Claude" || provider == "Antigravity"
}

var profileKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// clientSession projects one gateway session. It keeps only what the client depends on: ids that
// form a reference, the enums it branches on, the group label, and the agent provider, which the
// hub republishes in notification foregrounds to the phone's closed enum (NotificationState.kt).
// The host's status copy is the phone's; go clients render api.PresentStatus.
func clientSession(wire api.Session, machine string) (Session, bool) {
	ref := Reference{Machine: machine, TmuxID: wire.TmuxID, IdentityToken: wire.IdentityToken, PaneID: wire.ActivePaneID}
	if wire.Open.Target != nil {
		ref.ConversationID = wire.Open.Target.ConversationID
	}
	label, err := group.Parse(wire.Group)
	if !ref.valid() || err != nil || !wire.TerminalStatus.Valid() || wire.NameMode != api.NameAutomatic && wire.NameMode != api.NameManual {
		return Session{}, false
	}
	open := wire.Open
	unsupported := wire.Agent != nil && !knownProfileProvider(wire.Agent.Provider)
	if open.Kind == "direct" && open.Target != nil {
		ref.Root = open.Target.Root
		if ref.Root == "" {
			return Session{}, false
		}
	}
	switch open.Kind {
	case "direct", "managed":
		if open.Kind == "managed" && wire.Agent == nil || open.Kind == "direct" && (len(wire.RawPanes) != 0 || wire.Connection != nil) || open.Target == nil || *open.Target != ref.Target() || open.PaneID != "" || open.Generation != "" {
			return Session{}, false
		}
	case "terminal":
		if open.PaneID == ref.PaneID {
			ref.Generation = open.Generation
		}
		if open.Target != nil || !api.ValidUUID(open.Generation) || !slices.ContainsFunc(wire.RawPanes, func(p api.RawPane) bool { return p.PaneID == open.PaneID && p.Generation == open.Generation }) {
			return Session{}, false
		}
	case "choosePane", "external":
		if open.Target != nil || open.PaneID != "" || open.Generation != "" || open.Kind == "choosePane" && len(wire.RawPanes) < 2 {
			return Session{}, false
		}
	case "":
		return Session{}, false
	default:
		if target := open.Target; target != nil && *target != (api.Target{}) {
			ref.Root = target.Root
			if !ref.valid() || *target != ref.Target() {
				return Session{}, false
			}
		}
		unsupported = true
	}
	row := Session{Open: open, TerminalStatus: wire.TerminalStatus, ActivePaneID: wire.ActivePaneID, RawPanes: wire.RawPanes, Name: wire.TmuxName, NameMode: string(wire.NameMode), TerminalHandle: ref.Handle(), Ref: Ref{ref}, CWD: wire.CWD, ActiveCommand: wire.ActiveCommand, LaunchProfile: wire.LaunchProfile, AttachedClients: wire.AttachedClients, Connection: wire.Connection, Group: label, Parent: wire.Parent, ParentUnresolved: wire.ParentUnresolved, Previous: wire.Previous, Revision: wire.ParentRevision}
	row.ManagedCloseUnqualified = open.Kind == "managed" && wire.ManagedCloseUnqualified
	if unsupported {
		if a := wire.Agent; a != nil && (a.Provider == "" || a.PaneID != wire.ActivePaneID || !(api.PeerForeground{PID: a.PID, StartIdentity: a.StartIdentity}).ValidProcess() || wire.Connection != nil) {
			return Session{}, false
		}
		row.Open = api.SessionOpen{Kind: "unsupported"}
		row.RawPanes = nil
		return row, true
	}
	if agent := wire.Agent; agent != nil {
		if open.Kind == "managed" && agent.SessionProtocol != api.ManagedSessionProtocol {
			row.unqualifiedAgent = true
			return row, true
		}
		foreground := api.PeerForeground{Provider: agent.Provider, PID: agent.PID, StartIdentity: agent.StartIdentity}
		valid := api.ValidPeerForeground(foreground) && agent.Profile != "" && open.Kind == "managed"
		if open.Kind == "terminal" || open.Kind == "direct" || agent.Provider == "Antigravity" && open.Kind == "external" {
			valid = open.Kind != "managed" && agent.SessionProtocol == "" && foreground.ValidProcess()
		}
		if wire.Connection != nil || agent.PaneID != wire.ActivePaneID || !valid {
			return Session{}, false
		}
		row.Agent = &Agent{Provider: agent.Provider, Profile: agent.Profile, Label: agent.Label, PID: agent.PID, StartIdentity: agent.StartIdentity}
		row.Selection = agent.Selection
	}
	return row, true
}

// decodeResponse reads one same-release gateway object. Optional members may be null, missing
// members take their zero value, and unknown members are ignored. Check identities and enums
// only where the client relies on them.
func decodeResponse(operation string, encoded []byte, target peer) (any, bool) {
	if document := bytes.TrimLeft(encoded, " \t\r\n"); len(document) == 0 || document[0] != '{' {
		return nil, false
	}
	switch operation {
	case "list":
		var value api.Inventory
		if json.Unmarshal(encoded, &value) != nil || value.Machine.Handle != target.Machine || !value.Recovery.Known() {
			return nil, false
		}
		profiles := make(map[string]bool, len(value.Profiles))
		for i, profile := range value.Profiles {
			if !profileKeyPattern.MatchString(profile.Key) || strings.TrimSpace(profile.Label) == "" || profiles[profile.Key] {
				return nil, false
			}
			profiles[profile.Key] = true
			// A reader may keep an unknown profile visible without offering a launch.
			modes := make([]api.LaunchMode, 0, len(profile.Interfaces))
			if knownProfileProvider(profile.Provider) {
				for _, mode := range profile.Interfaces {
					if mode.Valid() && (mode == api.LaunchNative || profile.Provider != "") && !slices.Contains(modes, mode) {
						modes = append(modes, mode)
					}
				}
			}
			value.Profiles[i].Interfaces = modes
		}
		if value.Profiles == nil {
			value.Profiles = []api.Profile{}
		}
		observed := Peer{Label: target.Label, Machine: target.Machine, OK: true, TerminalUnavailable: value.TerminalUnavailable, ObservedAt: value.ObservedAt, Profiles: value.Profiles, Sessions: make([]Session, len(value.Sessions)), Recovery: &value.Recovery.Recovery}
		ids := make(map[string]bool, len(value.Sessions))
		for index, wire := range value.Sessions {
			row, ok := clientSession(wire, target.Machine)
			address := row.Ref.SessionRef().Address()
			if !ok || ids[address] {
				return nil, false
			}
			ids[address] = true
			observed.Sessions[index] = row
		}
		slices.SortStableFunc(observed.Sessions, CompareSessions)
		return observed, true
	case "start", "shell":
		var value api.ObservedSession
		if json.Unmarshal(encoded, &value) != nil {
			return nil, false
		}
		row, ok := clientSession(value.Session, target.Machine)
		if !ok {
			return nil, false
		}
		return ObservedSession{Label: target.Label, Machine: target.Machine, ObservedAt: value.ObservedAt.Format(time.RFC3339Nano), Session: row}, true
	case "quota_redeem":
		var value api.QuotaRedeemResult
		if json.Unmarshal(encoded, &value) != nil || value.Version != api.QuotaProtocol {
			return nil, false
		}
		switch value.Outcome {
		case "reset", "alreadyRedeemed", "noCredit", "nothingToReset":
			return value, true
		default:
			return nil, false
		}
	case "terminal_context":
		return decodeValue[api.TerminalContext](encoded)
	case "checkout":
		var value checkout.Report
		if json.Unmarshal(encoded, &value) != nil {
			return nil, false
		}
		if value.Repository != nil {
			for _, file := range value.Repository.Files {
				if !slices.Contains([]string{"M", "A", "D", "R", "N", "U"}, file.Code) {
					return nil, false
				}
			}
			normalizeLineCounts(value.Repository)
		}
		return value, true
	case "directory_search":
		return decodeValue[workdir.SearchResult](encoded)
	case "branch_inspect":
		return decodeValue[api.BranchNode](encoded)
	case "branch_capability":
		var value struct {
			Machine api.Machine `json:"machine"`
		}
		if json.Unmarshal(encoded, &value) != nil || value.Machine.Handle != target.Machine {
			return nil, false
		}
		return value.Machine.BranchProtocol, true
	case "parent_slot", "parent_acquire", "parent_settle":
		return decodeValue[api.ParentSlot](encoded)
	case "branch_decide", "branch_status":
		var value api.ParentEditReceipt
		if json.Unmarshal(encoded, &value) != nil || !slices.Contains([]string{api.ParentEditUnseen, api.ParentEditCommitted, api.ParentEditAborted, api.ParentEditUnresolved}, value.Disposition) {
			return nil, false
		}
		return value, true
	case "branch_reserve", "branch_complete_edit":
		var value api.BranchReservation
		if json.Unmarshal(encoded, &value) != nil || !slices.Contains([]string{api.BranchReserved, api.BranchCompleted, api.BranchCanceled}, value.Disposition) {
			return nil, false
		}
		return value, true
	case "terminal_read":
		return decodeValue[api.ReadResult](encoded)
	case "terminal_address", "managed_peer_address":
		var value api.PeerAddress
		if json.Unmarshal(encoded, &value) != nil || value.Sender == "" || value.Digest == "" {
			return nil, false
		}
		return value, true
	case "terminal_stop", "terminal_send", "terminal_keys", "terminal_text":
		var value api.WriteResult
		if json.Unmarshal(encoded, &value) != nil || value.Outcome != "written" && value.Outcome != "unknown" {
			return nil, false
		}
		return value, true
	case "close":
		var value api.CloseResult
		if json.Unmarshal(encoded, &value) != nil || !slices.Contains([]string{"written", "not_sent", "unknown"}, value.Interrupt) || !slices.Contains([]string{"closed", "not_closed", "unknown"}, value.Terminal) {
			return nil, false
		}
		return value, true
	case "terminal_inspect", "terminal_explain":
		var value api.Inspect
		if json.Unmarshal(encoded, &value) != nil || !value.TerminalStatus.Valid() {
			return nil, false
		}
		return value, true
	}
	return nil, false
}

func decodeValue[T any](encoded []byte) (any, bool) {
	var value T
	if json.Unmarshal(encoded, &value) != nil {
		return nil, false
	}
	return value, true
}

// normalizeLineCounts admits the explicit host measurement independently of
// file identity. A malformed measurement never prevents opening its file.
func normalizeLineCounts(repo *checkout.Repository) {
	coverage := repo.LineCountCoverage
	explicit := coverage == "complete" || coverage == "partial" || coverage == "unavailable"
	omitted := repo.Changed > len(repo.Files)
	complete := coverage == "complete" && repo.Conflicts == 0 && repo.Changed >= len(repo.Files) &&
		repo.Added != nil && repo.Removed != nil && *repo.Added >= 0 && *repo.Removed >= 0
	addedLeft, removedLeft := 0, 0
	if complete {
		addedLeft, removedLeft = *repo.Added, *repo.Removed
	}
	known := coverage == "partial" && omitted
	for i := range repo.Files {
		f := &repo.Files[i]
		if explicit && f.Code != "U" {
			if f.LineCountReason == "" && f.Added != nil && f.Removed != nil && *f.Added >= 0 && *f.Removed >= 0 {
				known = true
				if complete {
					if *f.Added > addedLeft || *f.Removed > removedLeft {
						complete = false
					} else {
						addedLeft -= *f.Added
						removedLeft -= *f.Removed
					}
				}
				continue
			}
			if f.Added == nil && f.Removed == nil &&
				(f.LineCountReason == "binary" || f.LineCountReason == "submodule" || f.LineCountReason == "special") {
				known = true
				continue
			}
		}
		complete = false
		f.Added, f.Removed, f.LineCountReason = nil, nil, "unmeasured"
		if f.Code == "U" {
			f.LineCountReason = "conflict"
		}
	}
	if complete && (omitted || addedLeft == 0 && removedLeft == 0) {
		return
	}
	repo.Added, repo.Removed, repo.LineCountCoverage = nil, nil, "unavailable"
	if known {
		repo.LineCountCoverage = "partial"
	}
}
