package api

import "slices"

const SessionObservationPath = "/v1/session-observations"

// SessionObservationRequest binds an observation to the selected pane or
// managed conversation. A raw sibling may be selected without making it active.
type SessionObservationRequest struct {
	Target     Target `json:"target"`
	Generation string `json:"generation,omitempty"`
}

func (request SessionObservationRequest) Matches(row Session) bool {
	target := request.Target
	if target.ConversationID != "" {
		return row.Open.Kind == "managed" && row.Open.Target != nil && *row.Open.Target == target
	}
	if row.TmuxID != target.TmuxID || row.IdentityToken != target.IdentityToken {
		return false
	}
	if target.Root != "" {
		return row.Open.Kind == "direct" && row.Open.Target != nil && *row.Open.Target == target
	}
	return request.Generation == "" && row.ActivePaneID == target.PaneID ||
		slices.ContainsFunc(row.RawPanes, func(p RawPane) bool {
			return p.PaneID == target.PaneID && (request.Generation == "" || request.Generation == p.Generation)
		})
}
