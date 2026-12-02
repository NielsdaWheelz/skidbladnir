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
	if p.window.Conversation == nil {
		return nil
	}
	scope := *p.window.Conversation
	var items []api.ReviewBindingItem
	seen := make(map[api.ReviewBindingItem]bool)
	for _, block := range p.window.Blocks {
		s := block.Source
		if s.ItemKind != "user" && s.ItemKind != "userMessage" {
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
	p.notice = "finding original…"
	ctx, cancel := context.WithCancel(p.ctx)
	p.seekCancel = cancel
	p.searching = true
	p.seekGeneration++
	generation := p.seekGeneration
	client := p.client
	return func() tea.Msg {
		result := passageSourceResolved{from: p, citation: citation, generation: generation}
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
				if session.Agent == nil || session.Agent.Interface != api.InterfaceManaged || !strings.EqualFold(session.Agent.Provider, expected.Provider) {
					continue
				}
				ref := session.Ref.Reference
				request := pageRequest(ref, "conversation", nil, "")
				request.Conversation = expected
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

func (p *passageView) acceptResolved(result passageSourceResolved) (tea.Model, tea.Cmd) {
	if result.from != p || !p.searching || result.generation != p.seekGeneration {
		return p, nil
	}
	p.searching = false
	p.seekCancel()
	p.seekCancel = nil
	if result.err != nil {
		p.notice = reviewError(result.err)
		return p, nil
	}
	p.sendAfterEdit = nil
	next := openPassageView(p.ctx, p.client, result.ref, result.session.Name)
	next.width, next.height, next.leave, next.previous = p.width, p.height, p.leave, p
	next.cwd, next.profile, next.parent = result.session.CWD, result.session.Agent.Profile, result.session.Parent
	next.latest = result.page
	next.showPage(result.page, false)
	if !next.highlight(result.citation.Parts) {
		next.cancel()
		p.notice = "original position unavailable"
		return p, nil
	}
	p.retireCheckout()
	next.ground = p.ground
	next.follow, next.focus, next.jumpBack = false, passageConversation, true
	p.notice = ""
	return next, tea.Batch(next.tick(), next.readBindings(), next.readCheckout())
}

func (p *passageView) returnParent() tea.Cmd {
	if p.previous != nil {
		return func() tea.Msg { return passageBack{} }
	}
	if p.parent == nil {
		return nil
	}
	parent := *p.parent
	return func() tea.Msg {
		inventory := p.client.InventoryMachine(p.ctx, parent.Machine)
		if inventory.OK {
			for _, session := range inventory.Value.(fleetclient.Peer).Sessions {
				if session.Ref.SessionRef() != parent {
					continue
				}
				if session.Agent != nil && session.Agent.Interface == api.InterfaceManaged {
					return passageOpened{from: p, ref: session.Ref.Reference, name: session.Name, cwd: session.CWD,
						profile: session.Agent.Profile, parent: session.Parent}
				}
				return passageControlAnswer{p, errors.New("parent uses a native terminal · open it from the session list")}
			}
		}
		return passageControlAnswer{p, errors.New("parent session unavailable")}
	}
}

func (p *passageView) cancelSeek() tea.Cmd {
	if p.seekCancel == nil {
		return nil
	}
	p.seekCancel()
	view, seek := p.latest.Conversation, p.seekID
	p.seekID, p.seekCancel = nil, nil
	p.searching = false
	if seek == nil || seek.Continuation == "" || view == nil {
		return nil
	}
	request := pageRequest(p.ref, "conversation", nil, "")
	request.Conversation = view
	request.Seek = &api.ReviewSeek{Cancel: true, Continuation: seek.Continuation}
	machine := p.ref.Machine
	return func() tea.Msg {
		var ignored api.ReviewPage
		_ = p.client.Review(p.ctx, machine, http.MethodPost, "/v1/review-pages", request, &ignored)
		return nil
	}
}
