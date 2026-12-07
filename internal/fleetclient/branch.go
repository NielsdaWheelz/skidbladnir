package fleetclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ClosePlan is a confirmation's exact mode and targets, in dispatch order.
// Its observations are only a preview. ConfirmClose acquires fresh fences.
type ClosePlan struct {
	Targets      []CloseTarget
	TerminalOnly bool
	observations []closeObservation
}

type CloseTarget struct {
	Ref     Reference          `json:"ref"`
	Name    string             `json:"name"`
	Label   string             `json:"machine"`
	Managed api.PeerForeground `json:"-"` // Per-target preview and dispatch choice.
}

func (target CloseTarget) WillInterrupt(terminalOnly bool) bool {
	return !terminalOnly && target.Managed.PID == 0
}

type CloseOutcome struct {
	CloseTarget
	Terminal  string `json:"terminal"`
	Interrupt string `json:"interrupt"`
	// Attempt retains local execution facts that the CLI's effect receipt does not carry.
	Attempt string `json:"-"`
}

type FenceReleaseFailure struct {
	CloseTarget
	Failure *Failure `json:"failure"`
}

type CloseReport struct {
	TerminalOnly   bool                  `json:"terminalOnly"`
	Proposed       []CloseTarget         `json:"proposed,omitempty"`
	Targets        []CloseOutcome        `json:"targets,omitempty"`
	Failure        *Failure              `json:"failure,omitempty"`
	CleanupFailure *Failure              `json:"cleanupFailure,omitempty"`
	FenceFailures  []FenceReleaseFailure `json:"fenceFailures,omitempty"`
}

// Complete reports whether every requested effect, including cleanup, is confirmed.
func (report CloseReport) Complete() bool {
	if len(report.Targets) == 0 || report.Failure != nil || report.CleanupFailure != nil || len(report.FenceFailures) != 0 {
		return false
	}
	for _, target := range report.Targets {
		if target.Terminal != "closed" || target.WillInterrupt(report.TerminalOnly) && target.Interrupt != "written" {
			return false
		}
	}
	return true
}

type closeObservation struct {
	node     api.BranchNode
	parent   int                    // postorder index, -1 for the root
	edge     api.BranchRegistration // the exact registration held by that parent
	obsolete []api.BranchRegistration
}

// Branch nodes identify the session, pane and direct process. Inventory also
// supplies the owned shell's generation, which confirmation must recheck.
func (inventory Peer) branchSession(ref Reference) (Session, *Failure) {
	if !inventory.OK || inventory.TerminalUnavailable && ref.ConversationID == "" {
		return Session{}, Failed("inventory_incomplete", "not_sent").Error
	}
	for _, row := range inventory.Sessions {
		current := row.Ref.Reference
		if current.Machine == ref.Machine && current.Target() == ref.Target() && (ref.Generation == "" || current.Generation == ref.Generation) {
			return row, nil
		}
	}
	return Session{}, Failed("SessionIdentityMismatch", "not_sent").Error
}

// NewBranchID mints an id for a parent edit, creation admission or close fence.
func NewBranchID() string {
	var id [16]byte
	rand.Read(id[:])
	return hex.EncodeToString(id[:])
}

func (client *Client) branch(ctx context.Context, ref api.SessionRef, input api.BranchRequest) Result {
	host, found := client.peerByMachine(ref.Machine)
	if !found {
		return Failed("machine_unknown", "not_sent")
	}
	input.Protocol, input.IdentityToken = api.BranchProtocol, ref.IdentityToken
	data, _ := json.Marshal(input)
	if len(data) > MaximumInputBytes {
		return Failed("input_limit", "not_sent")
	}
	operation := "branch_mutate"
	switch input.Action {
	case "inspect":
		operation = "branch_inspect"
	case "reserve":
		operation = "branch_reserve"
	case "edit-status":
		operation = "branch_status"
	case "set-parent", "abort-edit":
		operation = "branch_decide"
	case "complete":
		if input.Receipt != nil {
			operation = "branch_complete_edit"
		}
	}
	return client.call(ctx, host, operation, ref.Address(), data)
}

// A restore transfers bookkeeping, never permission to move a replacement.
// Only a definite stale-address refusal and an authoritative lifetime mapping
// allow submission of the same settlement against its new address.
func (client *Client) settleBranch(ctx context.Context, ref api.SessionRef, input api.BranchRequest) Result {
	result := client.branch(ctx, ref, input)
	if result.OK || result.Error.Code != "BranchChanged" || result.Error.Dispatch != "not_sent" {
		return result
	}
	observed := client.branch(ctx, ref, api.BranchRequest{Action: "inspect"})
	if !observed.OK {
		return result
	}
	node := observed.Value.(api.BranchNode)
	current := api.SessionRef{Machine: ref.Machine, ConversationID: node.Target.ConversationID, TmuxID: node.Target.TmuxID, IdentityToken: node.Target.IdentityToken}
	if current == ref || !slices.Contains(node.Previous, ref) {
		return result
	}
	return client.branch(ctx, current, input)
}

// PreviewClose consults only the relevant parent-owned registrations. A missing
// registered child must be established by its host; unreachable is not absent.
func (client *Client) PreviewClose(ctx context.Context, request Request) (ClosePlan, *Failure) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	return client.previewClose(ctx, request)
}

func (client *Client) previewClose(ctx context.Context, request Request) (ClosePlan, *Failure) {
	request.Operation = "close"
	root, failure := client.resolve(ctx, request)
	if failure != nil {
		return ClosePlan{}, failure
	}
	plan := ClosePlan{TerminalOnly: request.TerminalOnly}
	seen := map[api.SessionRef]bool{}
	machines := map[string]bool{}
	var visit func(api.BranchRegistration, *api.BranchNode, api.SessionRef) (int, *Failure)
	visit = func(edge api.BranchRegistration, parent *api.BranchNode, parentRef api.SessionRef) (int, *Failure) {
		if !machines[edge.Child.Machine] {
			if failure := client.checkBranchWriter(ctx, edge.Child.Machine); failure != nil {
				return -1, failure
			}
			machines[edge.Child.Machine] = true
		}
		result := client.branch(ctx, edge.Child, api.BranchRequest{Action: "inspect"})
		if !result.OK {
			if parent != nil && result.Error.Code == "SessionNotFound" {
				return -1, nil
			}
			return -1, result.Error
		}
		node := result.Value.(api.BranchNode)
		ref := Reference{Root: node.Target.Root, Machine: edge.Child.Machine, ConversationID: node.Target.ConversationID, TmuxID: node.Target.TmuxID, IdentityToken: node.Target.IdentityToken, PaneID: node.Target.PaneID}
		lifetime := ref.SessionRef()
		if parent == nil {
			if !ref.SessionEqual(root.ref) || ref.Root != root.ref.Root || (!request.TerminalOnly || ref.Root != "") && ref.PaneID != root.ref.PaneID {
				return -1, Failed("BranchChanged", "not_sent").Error
			}
			if !request.TerminalOnly {
				ref.Generation = root.ref.Generation
			}
		} else {
			if lifetime != edge.Child && !slices.Contains(node.Previous, edge.Child) {
				return -1, Failed("BranchUnresolved", "not_sent").Error
			}
			if !registeredUnder(node, edge, parentRef, parent.Previous) {
				return -1, nil
			}
		}
		if seen[lifetime] {
			return -1, Failed("BranchUnresolved", "not_sent").Error
		}
		if node.Pending {
			return -1, Failed("BranchPending", "not_sent").Error
		}
		seen[lifetime] = true
		observation := closeObservation{node: node, parent: -1, edge: edge}
		var direct []int
		for _, child := range node.Children {
			index, failure := visit(child, &node, lifetime)
			if failure != nil {
				return -1, failure
			}
			if index < 0 {
				observation.obsolete = append(observation.obsolete, child)
			} else {
				direct = append(direct, index)
			}
		}
		index := len(plan.Targets)
		for _, child := range direct {
			plan.observations[child].parent = index
		}
		host, _ := client.peerByMachine(ref.Machine)
		if ref.ConversationID != "" && plan.TerminalOnly {
			return -1, Failed("TerminalSurfaceUnavailable", "not_sent").Error
		}
		row, failure := client.inventoryPeer(ctx, host).branchSession(ref)
		if failure != nil {
			return -1, failure
		}
		target := CloseTarget{Ref: row.Ref.Reference, Name: node.Name, Label: host.Label}
		target.Managed, failure = row.controlForeground(plan.TerminalOnly)
		if failure != nil {
			return -1, failure
		}
		plan.Targets = append(plan.Targets, target)
		plan.observations = append(plan.observations, observation)
		return index, nil
	}
	if _, failure := visit(api.BranchRegistration{Child: root.ref.SessionRef()}, nil, api.SessionRef{}); failure != nil {
		return ClosePlan{}, failure
	}
	return plan, nil
}

// ConfirmClose fences every exact lifetime before any terminal dispatch, then
// spends the plan in postorder. Independent host effects can fail partway.
func (client *Client) ConfirmClose(ctx context.Context, plan ClosePlan) (report CloseReport) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	report.TerminalOnly = plan.TerminalOnly
	for _, target := range plan.Targets {
		report.Targets = append(report.Targets, CloseOutcome{CloseTarget: target, Terminal: "remaining", Interrupt: "not_sent", Attempt: "skipped"})
	}
	if len(report.Targets) == 0 {
		report.Failure = Failed("BranchChanged", "not_sent").Error
		return report
	}
	machines := make(map[string]bool)
	for _, target := range plan.Targets {
		if !machines[target.Ref.Machine] {
			if failure := client.checkBranchWriter(ctx, target.Ref.Machine); failure != nil {
				report.Failure = failure
				return report
			}
			machines[target.Ref.Machine] = true
		}
		managed, failure := client.controlForeground(ctx, resolved{ref: target.Ref}, plan.TerminalOnly)
		if failure != nil {
			report.Failure = failure
			return report
		}
		if managed != target.Managed {
			report.Failure = Failed("BranchChanged", "not_sent").Error
			return report
		}
	}
	id := NewBranchID()
	firstPrepared := len(plan.Targets)
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		var waiting sync.WaitGroup
		failures := make([]*Failure, len(plan.Targets)-firstPrepared)
		for index, target := range report.Targets[firstPrepared:] {
			if target.Terminal == "closed" {
				continue
			}
			waiting.Go(func() {
				result := client.branch(cleanup, target.Ref.SessionRef(), api.BranchRequest{Action: "release", CloseID: id})
				if !result.OK && result.Error.Code != "SessionNotFound" {
					failures[index] = result.Error
				}
			})
		}
		waiting.Wait()
		for index, failure := range failures {
			if failure != nil {
				report.FenceFailures = append(report.FenceFailures, FenceReleaseFailure{CloseTarget: plan.Targets[firstPrepared+index], Failure: failure})
			}
		}
	}()
	// Reverse postorder fences a parent before any of its children.
	for index := len(plan.Targets) - 1; index >= 0; index-- {
		target, observed := plan.Targets[index], plan.observations[index]
		mode := "terminal"
		if target.Managed.PID != 0 {
			mode = "managed"
		} else if target.WillInterrupt(plan.TerminalOnly) {
			mode = "interrupt"
		}
		result := client.branch(ctx, target.Ref.SessionRef(), api.BranchRequest{Action: "prepare", CloseID: id, Mode: mode, Expected: &observed.node})
		if result.OK || result.Error.Dispatch == "unknown" {
			firstPrepared = index
		}
		if !result.OK {
			report.Failure = result.Error
			return report
		}
	}
	// Workspace recovery can supersede a preview's proof of absence.
	for index, observed := range plan.observations {
		for _, child := range observed.obsolete {
			result := client.branch(ctx, child.Child, api.BranchRequest{Action: "inspect"})
			if !result.OK {
				if result.Error.Code == "SessionNotFound" {
					continue
				}
				report.Failure = result.Error
				return report
			}
			node := result.Value.(api.BranchNode)
			ref := api.SessionRef{Machine: child.Child.Machine, ConversationID: node.Target.ConversationID, TmuxID: node.Target.TmuxID, IdentityToken: node.Target.IdentityToken}
			if ref != child.Child && !slices.Contains(node.Previous, child.Child) || registeredUnder(node, child, plan.Targets[index].Ref.SessionRef(), observed.node.Previous) {
				report.Failure = Failed("BranchChanged", "not_sent").Error
				return report
			}
		}
	}
	// Complete all pruning while the validated parents still hold their close
	// fences, before the first interrupt or deletion.
	for index, observed := range plan.observations {
		for _, child := range observed.obsolete {
			parent := plan.Targets[index].Ref.SessionRef()
			result := client.branch(ctx, parent, api.BranchRequest{Action: "unlink", CloseID: id, Registration: &child})
			if !result.OK {
				report.Failure = result.Error
				return report
			}
		}
	}
	for index, target := range plan.Targets {
		ref, observed := target.Ref, plan.observations[index]
		outcome := &report.Targets[index]
		selected, found := client.peerByMachine(ref.Machine)
		if !found {
			outcome.Attempt = "not_sent"
			report.Failure = Failed("machine_unknown", "not_sent").Error
			return report
		}
		body := map[string]any{"identityToken": ref.IdentityToken, "closeId": id, "protocol": api.BranchProtocol}
		operation := "terminal_close"
		interrupt := target.WillInterrupt(plan.TerminalOnly)
		if target.Managed.PID != 0 {
			body["managed"] = target.Managed
			body["paneId"] = ref.PaneID
		} else if interrupt {
			operation = "close"
			body["paneId"] = ref.PaneID
			if ref.Root != "" {
				body["root"] = ref.Root
			}
		}
		data, _ := json.Marshal(body)
		outcome.Attempt = ""
		result := client.call(ctx, selected, operation, ref.SessionRef().Address(), data)
		if !result.OK {
			report.Failure = result.Error
			if result.Error.Dispatch == "not_sent" {
				outcome.Attempt = "not_sent"
				if result.Error.fromGateway {
					outcome.Attempt = "refused"
				}
			}
			if result.Error.Dispatch == "unknown" {
				switch {
				case target.Managed.PID != 0 && result.Error.fromGateway && result.Error.Code == "ManagedCloseUnconfirmed":
					// The gateway kept the pane open after an inconclusive native stop.
					outcome.Terminal = "remaining"
				case target.Managed.PID != 0 && result.Error.fromGateway && result.Error.Code == "ManagedWriterExitUnconfirmed":
					outcome.Terminal = "closed"
				default:
					outcome.Terminal = "unknown"
					if interrupt {
						outcome.Interrupt = "unknown"
					}
				}
			}
			return report
		}
		outcome.Terminal = "closed"
		if interrupt {
			closed := result.Value.(api.CloseResult)
			outcome.Interrupt = closed.Interrupt
			switch closed.Terminal {
			case "not_closed":
				outcome.Terminal = "remaining"
			case "unknown":
				outcome.Terminal = "unknown"
			}
			if outcome.Terminal != "closed" {
				return report
			}
		}
		// The exact lifetime stopped. A stale checkpoint may still be able to
		// restore a new lifetime under this parent. Its host proves absence
		// before we erase that parent's only admission record.
		if observed.parent >= 0 || observed.node.Relationship.Parent != nil {
			settled := client.branch(ctx, ref.SessionRef(), api.BranchRequest{Action: "inspect"})
			if settled.OK || settled.Error.Code != "SessionNotFound" {
				report.Failure = settled.Error
				if settled.OK {
					report.Failure = Failed("BranchChanged", "not_sent").Error
				}
				return report
			}
		}
		if observed.parent < 0 {
			report.CleanupFailure = client.unlinkFromParent(ctx, ref.SessionRef(), observed.node)
		} else {
			parent := plan.Targets[observed.parent].Ref.SessionRef()
			result := client.branch(ctx, parent, api.BranchRequest{Action: "unlink", CloseID: id, Registration: &observed.edge})
			if !result.OK {
				report.Failure = result.Error
				return report
			}
		}
		if outcome.Interrupt == "unknown" {
			return report
		}
	}
	return report
}

// registeredUnder compares an exact generation after both session lifetimes have
// been resolved by their respective hosts.
func registeredUnder(child api.BranchNode, edge api.BranchRegistration, parent api.SessionRef, previous []api.SessionRef) bool {
	r := child.Relationship
	return r.Revision == edge.Revision && r.Parent != nil && (*r.Parent == parent || slices.Contains(previous, *r.Parent))
}

// A positive child-side acknowledgement permits retiring its registration.
// The old parent and child references may have proven restore mappings.
func (client *Client) unlinkFromParent(ctx context.Context, child api.SessionRef, node api.BranchNode) *Failure {
	if node.Relationship.Parent == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if failure := client.checkBranchWriter(ctx, node.Relationship.Parent.Machine); failure != nil {
		return failure
	}
	observed := client.branch(ctx, *node.Relationship.Parent, api.BranchRequest{Action: "inspect"})
	if !observed.OK {
		if observed.Error.Code == "SessionNotFound" {
			return nil
		}
		return observed.Error
	}
	parent := observed.Value.(api.BranchNode)
	current := api.SessionRef{Machine: node.Relationship.Parent.Machine, ConversationID: parent.Target.ConversationID, TmuxID: parent.Target.TmuxID, IdentityToken: parent.Target.IdentityToken}
	if current != *node.Relationship.Parent && !slices.Contains(parent.Previous, *node.Relationship.Parent) {
		return Failed("BranchUnresolved", "not_sent").Error
	}
	for _, edge := range parent.Children {
		if edge.Revision == node.Relationship.Revision && (child == edge.Child || slices.Contains(node.Previous, edge.Child)) {
			return client.branch(ctx, current, api.BranchRequest{Action: "unlink", Registration: &edge}).Error
		}
	}
	// A second edit can remove the child before its first destination receives
	// completion. Retire that pending generation for each proven child lifetime;
	// the parent may still hold the original reference across a child restore.
	if parent.Pending {
		for _, lifetime := range slices.Concat([]api.SessionRef{child}, node.Previous) {
			edge := api.BranchRegistration{Child: lifetime, Revision: node.Relationship.Revision}
			result := client.branch(ctx, current, api.BranchRequest{Action: "unlink", Registration: &edge})
			if !result.OK {
				return result.Error
			}
		}
	}
	return nil
}
