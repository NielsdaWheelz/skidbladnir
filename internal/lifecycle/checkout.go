package lifecycle

import (
	"context"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/checkout"
)

// CheckoutLocations reads all candidate locations in one SQLite snapshot.
// Native instances in the same tmux session describe different panes, but
// only that session's observed active pane contributes a location.
func (s *Store) CheckoutLocations(ctx context.Context, self api.LiveTarget) ([]checkout.Standing, bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT binding,workspace,coalesce(json_extract(cast(display AS text),'$.activePaneId'),'')
        FROM instance WHERE phase IN ('active','closing') ORDER BY id`)
	if err != nil {
		return nil, true, err
	}
	defer rows.Close()
	type observed struct {
		candidate       checkout.Standing
		active          string
		found, conflict bool
	}
	groups := make(map[api.SessionRef]observed)
	incomplete := false
	own := api.SessionRef{Machine: self.Address.Host}
	if native, ok := self.BindingTarget(); ok {
		own = native.SessionRef(s.host)
	} else {
		own.ConversationID = self.Binding.(api.ManagedBinding).Conversation
	}
	for rows.Next() {
		var raw []byte
		var folder, active string
		if err := rows.Scan(&raw, &folder, &active); err != nil {
			return nil, true, err
		}
		binding, err := api.DecodeSessionBinding(raw)
		if err != nil {
			incomplete = true
			continue
		}
		var ref api.SessionRef
		var pane string
		if native, ok := (api.LiveTarget{Binding: binding}).BindingTarget(); ok {
			ref = native.SessionRef(s.host)
			pane = native.PaneID
		} else {
			ref = api.SessionRef{Machine: s.host, ConversationID: binding.(api.ManagedBinding).Conversation}
		}
		if ref == own {
			continue
		}
		o, exists := groups[ref]
		if exists && o.active != active {
			o.conflict = true
		}
		o.active = active
		if pane == active {
			o.conflict = o.conflict || o.found && o.candidate.Folder != folder
			o.candidate, o.found = checkout.Standing{Ref: ref, Folder: folder}, true
		}
		groups[ref] = o
	}
	if err := rows.Err(); err != nil {
		return nil, true, err
	}
	var candidates []checkout.Standing
	for _, o := range groups {
		if o.conflict || !o.found || o.candidate.Folder == "" {
			incomplete = true
			continue
		}
		candidates = append(candidates, o.candidate)
	}
	slices.SortFunc(candidates, func(a, b checkout.Standing) int { return strings.Compare(a.Ref.Address(), b.Ref.Address()) })
	return candidates, incomplete, nil
}
