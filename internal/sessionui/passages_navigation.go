package sessionui

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type passageBindings struct {
	view  *passageView
	scope api.ReviewConversation
	items []api.ReviewBinding
}

func (p *passageView) readBindings() tea.Cmd {
	if p.window.Conversation == nil || p.window.WorkID != "" {
		return nil
	}
	scope := *p.window.Conversation
	var items []api.ReviewBindingItem
	seen := make(map[api.ReviewBindingItem]bool)
	for _, block := range p.window.Blocks {
		s := block.Source
		if s.ItemKind != "user" && s.ItemKind != "userMessage" && s.ItemKind != "user_message" {
			continue
		}
		item := api.ReviewBindingItem{Turn: s.Turn, Item: s.Item}
		if !seen[item] {
			items = append(items, item)
			seen[item] = true
		}
	}
	if len(items) == 0 {
		return nil
	}
	machine := p.ref.Machine
	return func() tea.Msg {
		var all []api.ReviewBinding
		for batch := range slices.Chunk(items, api.ReviewPageEntries) {
			query := api.ReviewBindingQuery{Provider: scope.Provider, Account: scope.Account, Thread: scope.Thread, Items: batch}
			found, err := p.client.ReviewBindings(p.ctx, machine, query)
			if err != nil {
				return nil
			}
			all = append(all, found...)
		}
		return passageBindings{p, scope, all}
	}
}

type passageSourceResolved struct {
	panes      *paneSelection
	generation uint64
	from       *passageView
	ref        fleetclient.Reference
	session    fleetclient.Session
	page       api.ReviewPage
	citation   api.ReviewCitation
	err        error
}

func (p *passageView) resolveCitation(citation api.ReviewCitation) tea.Cmd {
	if len(citation.Parts) == 0 {
		return nil
	}
	source := citation.Parts[0].Source
	expected := &api.ReviewConversation{Provider: source.Provider, Account: source.Account, Thread: source.Thread}
	p.inform("finding original…")
	ctx, cancel := context.WithCancel(p.ctx)
	p.seekCancel = cancel
	p.searching = true
	p.seekGeneration++
	generation := p.seekGeneration
	client := p.client
	var panes *paneSelection
	if _, selecting := p.browser.navActivation.(navCitation); selecting {
		panes = p.browser.nav
	}
	return func() tea.Msg {
		result := passageSourceResolved{from: p, citation: citation, generation: generation, panes: panes}
		offline := false
		machines := client.Machines()
		if i := slices.IndexFunc(machines, func(m fleetclient.Machine) bool {
			return m.Handle == citation.Route.Machine
		}); i > 0 {
			machines[0], machines[i] = machines[i], machines[0]
		}
		for _, machine := range machines {
			if ctx.Err() != nil {
				return nil
			}
			inventory := client.InventoryMachine(ctx, machine.Handle)
			if !inventory.OK {
				offline = offline || machine.Handle == citation.Route.Machine
				continue
			}
			sessions := inventory.Value.(fleetclient.Peer).Sessions
			if i := slices.IndexFunc(sessions, func(s fleetclient.Session) bool {
				return s.Ref.SessionRef() == citation.Route
			}); i > 0 {
				sessions[0], sessions[i] = sessions[i], sessions[0]
			}
			for _, session := range sessions {
				if session.Agent == nil || !strings.EqualFold(session.Agent.Provider, expected.Provider) {
					continue
				}
				ref := session.Ref.Reference
				request := pageRequest(ref, "conversation", nil, "")
				request.Conversation = expected
				request.WorkID = citation.WorkID
				request.Seek = &api.ReviewSeek{Parts: citation.Parts}
				for ctx.Err() == nil {
					var page api.ReviewPage
					err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", request, &page)
					if err != nil {
						var failure *fleetclient.Failure
						if errors.As(err, &failure) && failure.Code == "ReviewPositionUnavailable" {
							result.err = err
							return result
						}
						break
					}
					if page.WorkID != citation.WorkID || page.Conversation == nil ||
						!page.Conversation.MatchesAccount(expected.Provider, expected.Account) || page.Conversation.Thread != expected.Thread ||
						page.Session != ref.SessionRef() || citation.WorkID != "" &&
						slices.ContainsFunc(page.Blocks, func(block api.ReviewBlock) bool { return block.WorkID != citation.WorkID }) {
						break
					}
					if page.SeekState == "finding" && page.Continuation != "" {
						request.Seek.Continuation = page.Continuation
						continue
					}
					if page.SeekState == "found" {
						result.ref, result.session, result.page = ref, session, page
						return result
					}
					break
				}
			}
		}
		if offline {
			result.err = errors.New("source offline")
		} else {
			result.err = errors.New("original position unavailable")
		}
		return result
	}
}

func (p *passageView) cancelSeek() tea.Cmd {
	if p.seekCancel == nil {
		return nil
	}
	p.seekCancel()
	request := *p.seekRequest
	p.seekRequest, p.seekCancel = nil, nil
	p.quoteDraft = nil
	p.searching = false
	if request.Seek == nil || request.Seek.Continuation == "" || request.Conversation == nil {
		return nil
	}
	request.Seek = &api.ReviewSeek{Cancel: true, Continuation: request.Seek.Continuation}
	machine := p.ref.Machine
	return func() tea.Msg {
		var ignored api.ReviewPage
		_ = p.client.Review(p.ctx, machine, http.MethodPost, "/v1/review-pages", request, &ignored)
		return nil
	}
}
