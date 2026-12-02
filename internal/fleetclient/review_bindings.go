package fleetclient

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ReviewBindings reads exact accepted items from their owning homes. A child
// worker supplies the route and receipt. The home alone holds its citation text.
func (client *Client) ReviewBindings(ctx context.Context, execution string, query api.ReviewBindingQuery) ([]api.ReviewBinding, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	var observed api.ReviewBindingResponse
	if err := client.Review(ctx, execution, http.MethodPost, "/v1/review-bindings", query, &observed); err != nil {
		return nil, err
	}

	bindings := make(map[api.ReviewBindingItem]api.ReviewBinding, len(query.Items))
	conflicts := make(map[api.ReviewBindingItem]bool)
	merge := func(result api.ReviewBindingResponse) {
		for _, item := range result.Conflicts {
			conflicts[item] = true
		}
		for _, current := range result.Bindings {
			item := current.ReviewBindingItem
			if !slices.Contains(query.Items, item) {
				continue
			}
			if prior, exists := bindings[item]; exists && prior.ActionID != current.ActionID {
				conflicts[item] = true
			}
			bindings[item] = current
		}
	}
	merge(observed)
	homes := make(map[string][]api.ReviewBindingAside)
	for _, link := range observed.Asides {
		r := link.Receipt
		item := api.ReviewBindingItem{Turn: r.ActualRoot, Item: r.AcceptedItem}
		if conflicts[item] || !slices.Contains(query.Items, item) || r.State != "accepted" ||
			r.Target.Session.Machine != execution || r.Target.Account != query.Account ||
			r.Target.Thread != query.Thread || !strings.EqualFold(r.Target.Foreground.Provider, query.Provider) ||
			!api.ValidUUID(link.AsideID) || !api.ValidUUID(r.ActionID) {
			continue
		}
		homes[link.Home.Machine] = append(homes[link.Home.Machine], link)
	}
	read := func(home string) error {
		var result api.ReviewBindingResponse
		if err := client.Review(ctx, home, http.MethodPost, "/v1/review-bindings", query, &result); err != nil {
			return err
		}
		merge(result)
		return nil
	}
	for home, links := range homes {
		if home != execution && read(home) != nil {
			continue
		}
		changed := false
		for _, link := range links {
			r := link.Receipt
			item := api.ReviewBindingItem{Turn: r.ActualRoot, Item: r.AcceptedItem}
			if conflicts[item] || bindings[item].ActionID == r.ActionID {
				continue
			}
			if bindings[item].ActionID != "" {
				conflicts[item] = true
				continue
			}
			path := asideTurnPath(link.Home.Handle(), link.AsideID, r.ActionID) + "/receipt"
			var settled api.ReviewAsideTurn
			// This repairs the home ledger using an already executed action's receipt.
			if err := client.Review(ctx, home, http.MethodPut, path, r, &settled); err == nil {
				changed = true
			}
		}
		if changed {
			_ = read(home)
		}
	}
	out := make([]api.ReviewBinding, 0, len(bindings))
	for _, item := range query.Items {
		if binding, ok := bindings[item]; ok && !conflicts[item] {
			out = append(out, binding)
		}
	}
	return out, nil
}
