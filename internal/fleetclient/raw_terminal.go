package fleetclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// RawTerminalTarget carries one selected inventory row across to the terminal
// process. Session control references continue to identify a pane separately.
type RawTerminalTarget struct {
	Reference
	Generation string          `json:"generation,omitempty"`
	Live       *api.LiveTarget `json:"live,omitempty"`
}

func RawTerminalForLive(target api.LiveTarget) (RawTerminalTarget, bool) {
	bound, ok := target.BindingTarget()
	if !ok || !target.Valid() {
		return RawTerminalTarget{}, false
	}
	raw := RawTerminalTarget{Reference: ReferenceFromTarget(target.Address.Host, bound), Live: &target}
	if owned, ok := target.Binding.(api.OwnedBinding); ok {
		raw.Generation = owned.Generation
	}
	return raw, true
}

func (target RawTerminalTarget) RefersTo(other RawTerminalTarget) bool {
	return target.Reference.SessionEqual(other.Reference) && target.PaneID == other.PaneID &&
		target.Root == other.Root && target.Generation == other.Generation
}

func (row Session) RawTerminal(pane api.RawPane) RawTerminalTarget {
	ref := row.Ref.Reference
	ref.PaneID = pane.PaneID
	return RawTerminalTarget{Reference: ref, Generation: pane.Generation}
}

func (row Session) HasTerminal(target RawTerminalTarget) bool {
	if !row.Ref.SessionEqual(target.Reference) {
		return false
	}
	if target.Root != "" {
		return row.Open.Kind == "direct" && target.Generation == "" && row.Ref.Reference == target.Reference
	}
	return slices.ContainsFunc(row.RawPanes, func(pane api.RawPane) bool {
		return pane.PaneID == target.PaneID && pane.Generation == target.Generation
	})
}

// The viewer can be on a different pane from the workspace's active pane.
// Verify its original binding, then preview closure of the owning session.
func (client *Client) PreviewTerminalClose(ctx context.Context, target RawTerminalTarget) (ClosePlan, *Failure) {
	inventory := client.InventoryMachine(ctx, target.Machine)
	if !inventory.OK {
		return ClosePlan{}, inventory.Error
	}
	for _, row := range inventory.Value.(Peer).Sessions {
		if row.HasTerminal(target) {
			return client.PreviewClose(ctx, Request{Operation: "close", Ref: row.Ref.Reference})
		}
	}
	return ClosePlan{}, Failed("TerminalTargetChanged", "not_sent").Error
}

func (target RawTerminalTarget) valid() bool {
	if target.Live != nil {
		exact, ok := RawTerminalForLive(*target.Live)
		return ok && target.Reference == exact.Reference && target.Generation == exact.Generation
	}
	return target.Reference.valid() && (target.Root != "" && target.Generation == "" || target.Root == "" && api.ValidUUID(target.Generation))
}

func (target RawTerminalTarget) Encode() string {
	encoded, _ := json.Marshal(target)
	return base64.RawURLEncoding.EncodeToString(encoded)
}

func DecodeRawTerminalTarget(encoded string) (RawTerminalTarget, error) {
	var target RawTerminalTarget
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if len(encoded) > 4096 || err != nil || json.Unmarshal(data, &target) != nil || !target.valid() || target.Encode() != encoded {
		return RawTerminalTarget{}, errors.New("invalid raw terminal target")
	}
	return target, nil
}

func (client *Client) ShellGrid(ctx context.Context, target RawTerminalTarget) (api.TerminalGrid, error) {
	var grid api.TerminalGrid
	request := map[string]string{"identityToken": target.IdentityToken, "paneId": target.PaneID, "generation": target.Generation}
	err := client.Review(ctx, target.Machine, http.MethodPost, "/v1/sessions/"+target.TmuxID+"/terminal/grid", request, &grid)
	if err == nil && (grid.Generation != target.Generation || len(grid.Rows) == 0 || len(grid.Rows) != len(grid.Wrapped)) {
		err = Failed("TerminalTargetChanged", "not_sent").Error
	}
	return grid, err
}

// RunShellBlock opens only the raw pane returned for this explicit run. A lost reply is ambiguous.
func (client *Client) RunShellBlock(ctx context.Context, in api.ReviewShellRun) (RawTerminalTarget, error) {
	var result api.LiveTarget
	ref := in.Target.Session
	if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/reviews/"+ref.Handle()+"/shell-blocks", in, &result); err != nil {
		return RawTerminalTarget{}, err
	}
	target, ok := RawTerminalForLive(result)
	if !ok || result.Address.Host != ref.Machine {
		return RawTerminalTarget{}, Failed("protocol_error", "unknown").Error
	}
	return target, nil
}
