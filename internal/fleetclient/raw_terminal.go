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
	Generation string               `json:"generation,omitempty"`
	Live       *api.LiveTarget      `json:"live,omitempty"`
	Store      api.StoreIncarnation `json:"storeIncarnation,omitempty"`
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

func (target RawTerminalTarget) cliRef() Ref {
	ref := target.Reference
	ref.Generation = target.Generation
	return Ref{ref}
}

func (target RawTerminalTarget) RefersTo(other RawTerminalTarget) bool {
	return target.Reference.SessionEqual(other.Reference) && target.PaneID == other.PaneID &&
		target.Root == other.Root && target.Generation == other.Generation
}

func (row Session) RawTerminal(pane api.RawPane) RawTerminalTarget {
	ref := row.Ref.Reference
	ref.PaneID = pane.PaneID
	return row.BindRawTerminal(RawTerminalTarget{Reference: ref, Generation: pane.Generation})
}

// BindRawTerminal preserves the display reference when the inventory cannot
// bind it to one current instance. Only a bound terminal can receive input.
func (row Session) BindRawTerminal(target RawTerminalTarget) RawTerminalTarget {
	selected := target.Live
	target.Live = nil
	var match RawTerminalTarget
	for _, live := range row.LiveTargets {
		raw, ok := RawTerminalForLive(live)
		if !ok || !raw.RefersTo(target) {
			continue
		}
		if match.Live != nil || selected != nil && *selected != live {
			return target
		}
		match = raw
	}
	if match.Live != nil {
		return match
	}
	return target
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
func (target RawTerminalTarget) valid() bool {
	if target.Store != "" && (target.Live == nil || !api.ValidUUID(string(target.Store))) {
		return false
	}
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

func (client *Client) ReviewedShell(ctx context.Context, source api.LiveAddress, key api.OperationKey, command *api.ReviewedShell) (api.ReviewedShellReceipt, error) {
	method := http.MethodGet
	var body []byte
	if command != nil {
		if command.Source.Address != source {
			return api.ReviewedShellReceipt{}, errors.New("reviewed shell source changed")
		}
		var err error
		body, err = api.EncodeJSON(command)
		if err != nil {
			return api.ReviewedShellReceipt{}, err
		}
		method = http.MethodPut
	}
	r, err := lifecycleCall[api.ReviewedShellReceipt](ctx, client, source.Host, source.Enrollment, method, "/v2/review-shells/"+key.String(), body)
	if err != nil {
		return r, err
	}
	valid := r.Operation == key && slices.Contains([]string{"pending", "sending", "sent", "refused", "unresolved"}, r.Input)
	if b := r.Birth; b != nil {
		valid = valid && b.Operation.Valid() && b.Operation.Incarnation == key.Incarnation
		if target := b.Target; target != nil {
			_, owned := target.Binding.(api.OwnedBinding)
			valid = valid && owned && target.Valid() && target.Address.Host == source.Host && target.Address.Enrollment == source.Enrollment
		} else if b.Phase == api.LaunchOpened {
			valid = false
		}
	}
	if !valid || !r.Historical && r.Input == "sent" && (r.Birth == nil || r.Birth.Target == nil) {
		return r, Failed("protocol_error", wireRoute{write: command != nil}.dispatch()).Error
	}
	return r, nil
}
