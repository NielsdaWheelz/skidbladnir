package sessionui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/charmbracelet/x/ansi"
)

// Keep the displayed offer fixed until the user chooses it, even if a page refresh arrives.
type passageOutputActions struct {
	block    api.ReviewBlock
	target   api.ReviewTarget
	epoch    string
	row, top int
}

func (p *passageView) selectedOutputBlock() *api.ReviewBlock {
	b := p.selectedLiveBlock()
	if b == nil || p.window.WorkID != "" || p.latest.Target == nil || p.child != nil || p.note ||
		len(b.Templates)+len(b.ShellCommands)+len(b.LinkedFiles) == 0 {
		return nil
	}
	return b
}

func (a *passageOutputActions) count() int {
	return len(a.block.Templates) + len(a.block.ShellCommands) + len(a.block.LinkedFiles)
}

func (a *passageOutputActions) shell() (api.ReviewShellCommand, bool) {
	i := a.row - len(a.block.Templates)
	if i < 0 || i >= len(a.block.ShellCommands) {
		return api.ReviewShellCommand{}, false
	}
	return a.block.ShellCommands[i], true
}

func (p *passageView) outputActionPage(width, height int) (pageContent, string) {
	a := p.outputActions
	page := pageContent{title: "output actions", more: make(map[int][]line, 1)}
	keys := "esc back"
	add := func(label, action string, detail func() []string) {
		at := len(page.rows)
		page.rows = append(page.rows, line{{text: displaytext.SingleLine(label)}})
		if at == a.row {
			page.more[at] = pageTextRows(detail())
			keys = action + " · esc back"
		}
	}
	for _, template := range a.block.Templates {
		add(template.Label, "ctrl+y use template", func() []string { return wrapped(template.Text, width-2) })
	}
	for _, command := range a.block.ShellCommands {
		add("terminal command · "+command.Checkout, "enter review run", func() []string {
			return strings.Split(ansi.Hardwrap(strconv.Quote(command.Command), max(1, width-2), true), "\n")
		})
	}
	for _, link := range a.block.LinkedFiles {
		add("linked file", "enter inspect file", func() []string {
			paragraphs := []string{link.Label}
			if notice := a.block.LinkedFileNotice; notice != "" {
				paragraphs = append(paragraphs, "", notice)
			}
			return wrappedParagraphs(paragraphs, width-2)
		})
	}
	if a.count() > 1 {
		keys += " · ↑↓ choose"
	}
	if len(page.more[a.row])+1 > height-pageBody {
		keys += " · pgup/pgdn read"
	}
	return page, keys
}

func (p *passageView) outputActionKey(key string) tea.Cmd {
	a := p.outputActions
	switch key {
	case "esc":
		p.outputActions = nil
	case "up", "down":
		step := 1
		if key == "up" {
			step = -1
		}
		a.row, a.top = max(0, min(a.count()-1, a.row+step)), 0
	case "pgup", "pgdown":
		page, _ := p.outputActionPage(p.textW, p.height)
		room := max(1, p.height-pageBody)
		last := max(0, len(page.more[a.row])+1-room)
		a.top = min(max(0, min(a.top, last)+pageReadStep(key, room)), last)
	case "ctrl+y", "enter":
		// Inserting focuses the composer. Repeating its key must never submit the draft.
		template := a.row < len(a.block.Templates)
		if template != (key == "ctrl+y") {
			return nil
		}
		if command, ok := a.shell(); ok {
			p.askOutputShell(a, command)
			return nil
		}
		p.outputActions = nil
		current := p.selectedOutputBlock()
		if current != nil && current.ID == a.block.ID && *p.latest.Target == a.target && p.latest.Epoch == a.epoch {
			if i := a.row - len(a.block.Templates) - len(a.block.ShellCommands); i >= 0 {
				link := a.block.LinkedFiles[i]
				if current.Detail != nil && a.block.Detail != nil && *current.Detail == *a.block.Detail && slices.Contains(current.LinkedFiles, link) {
					req := pageRequest(p.ref, "conversation", nil, "")
					req.Conversation, req.Epoch, req.Detail = p.window.Conversation, p.window.Epoch, current.Detail
					var cmd tea.Cmd
					p.linkedFile, cmd = newLinkedFile(p.ctx, p.client, fleetclient.LinkedFileSource{Machine: p.ref.Machine, Live: &req, Link: link})
					return cmd
				}
			} else if template {
				t := a.block.Templates[a.row]
				if slices.Contains(current.Templates, t) {
					return p.useOutputTemplate(t)
				}
			}
		}
		p.fail("this output changed · select it again")
	}
	return nil
}

func (p *passageView) askOutputShell(a *passageOutputActions, command api.ReviewShellCommand) {
	if p.live == nil {
		p.fail("reopen the live conversation to run this command")
		return
	}
	source := *p.live
	peer := p.browser.peerIndex(source.Address.Host)
	if peer < 0 || !p.browser.peers[peer].OK || p.browser.peers[peer].LifecycleAuthority == nil {
		p.fail("host authority unavailable · refresh the conversation")
		return
	}
	host := p.browser.peers[peer].LifecycleAuthority.HostIdentity
	route := p.client.CurrentRoute(source.Address.Host)
	b, managed := source.Binding.(api.ManagedBinding)
	if !source.Valid() || !managed || b.Epoch != a.epoch || b.Conversation != a.target.Thread || b.Account.Scope() != a.target.Account ||
		host.Host != source.Address.Host || host.Enrollment != source.Address.Enrollment || !api.ValidUUID(string(host.StoreIncarnation)) || route == "" {
		p.fail("command source changed · reopen the live conversation")
		return
	}
	request := api.ReviewedShell{Source: source, Run: api.ReviewShellRun{Target: a.target, Epoch: a.epoch, Block: command}}
	p.askInBar(&question{verb: "run", check: func(m *model) barFacts {
		current := p.selectedOutputBlock()
		now, _ := a.shell()
		if p.outputActions != a || p.terminalDrawer != nil || current == nil || current.ID != a.block.ID || current.Source != a.block.Source || now != command ||
			!slices.Contains(current.ShellCommands, command) || !p.workScope(a.target, a.epoch) || p.live == nil || *p.live != source {
			return barFacts{ended: statusFailure{"this output changed · select it again"}}
		}
		i := m.peerIndex(source.Address.Host)
		if i < 0 || !m.peers[i].OK || m.peers[i].LifecycleAuthority == nil || m.peers[i].LifecycleAuthority.HostIdentity != host ||
			p.client.CurrentRoute(source.Address.Host) != route || !p.legacyActionsAllowed() {
			return barFacts{ended: statusFailure{"command host changed · reopen the live conversation"}}
		}
		left, top, width, height := m.stage()
		page, _ := p.outputActionPage(width, height)
		f := barFacts{subject: "in terminal", evidence: []string{"checkout ‹" + command.Checkout + "›"}, grant: fmt.Sprintf("%d,%d %dx%d", left, top, width, height)}
		if p.width != width || p.height != height || !p.fitsStage() || len(page.more[a.row])+1 > height-pageBody || slices.ContainsFunc(page.more[a.row], func(row line) bool { return row.width() > width-2 }) {
			f.why = "widen to run"
		}
		return f
	}, perform: func(*model) tea.Cmd {
		p.outputActions = nil
		return p.dispatchOutputShell(request, host.StoreIncarnation)
	}})
}

func (p *passageView) dispatchOutputShell(q api.ReviewedShell, store api.StoreIncarnation) tea.Cmd {
	source, request := q.Source, q.Run
	d := p.newTerminalDrawer()
	d.mode = "running-command"
	return func() tea.Msg {
		event := passageTerminalEvent{view: p, drawer: d}
		raw, err := api.EncodeJSON(q)
		if err != nil {
			event.err = err
			return event
		}
		path := filepath.Join(p.stateDir, "reviewed-shells", fmt.Sprintf("%x", sha256.Sum256(raw)))
		key, existing, err := reviewedShellKey(d.ctx, path, store)
		if err != nil {
			event.err = err
			return event
		}
		var r api.ReviewedShellReceipt
		put := !existing
		if existing {
			r, err = p.client.ReviewedShell(d.ctx, source.Address, key, nil)
			var f *fleetclient.Failure
			put = key.Incarnation == store && (err == nil && !r.Historical && !r.Paused && r.Input == "pending" || errors.As(err, &f) && f.Code == "OperationUnobserved")
		}
		if put {
			r, err = p.client.ReviewedShell(d.ctx, source.Address, key, &q)
			if err != nil && d.ctx.Err() == nil {
				// A missing or lost response permits observation only on this click.
				if observed, e := p.client.ReviewedShell(d.ctx, source.Address, key, nil); e == nil {
					r, err = observed, nil
				}
			}
		}
		ack := func() { acknowledgeReviewedShell(p.ctx, path, key) }
		var missing *fleetclient.Failure
		if key.Incarnation != store && errors.As(err, &missing) && missing.Code == "OperationUnobserved" {
			event.shellResult = &reviewedShellResult{note: "host was restored · original command outcome unknown", key: key, forget: ack}
			return event
		}
		if err != nil {
			event.err = fmt.Errorf("select the same offer to check %s (%w)", key.String(), err)
			return event
		}
		switch {
		case r.Historical || r.Input == "unresolved" || r.Input == "pending" && r.Birth != nil && (r.Birth.Phase == api.LaunchUnresolved || r.Birth.Phase == api.LaunchPartial):
			note := "first command outcome unknown"
			if r.Input == "pending" {
				note = "shell birth unresolved · first command unspent"
			}
			if r.Historical {
				note = "historical command receipt · " + r.Input
			}
			result := &reviewedShellResult{note: note, key: key, forget: ack}
			if !r.Historical && r.Birth != nil && r.Birth.Target != nil {
				target, _ := fleetclient.RawTerminalForLive(*r.Birth.Target)
				result.choice = &shellChoice{request.Block.Checkout, target}
			}
			event.shellResult = result
		case r.Paused && r.Input == "pending":
			event.err = errors.New("host writes paused · select the same offer after recovery")
		case r.Input == "refused":
			event.err = fmt.Errorf("first command refused · %s", r.Reason)
			if r.Birth != nil && r.Birth.Target != nil {
				event.err = fmt.Errorf("%w · close the held shell %s", event.err, r.Birth.Target.Address.Instance)
			}
			event.shellAck = ack
		case r.Input == "sent":
			target, _ := fleetclient.RawTerminalForLive(*r.Birth.Target)
			event.created = &shellChoice{request.Block.Checkout, target}
			event.shellAck = ack
		default:
			event.err = fmt.Errorf("first command %s · select the same offer to check %s", r.Input, key.String())
		}
		return event
	}
}

// A lost response or closed drawer leaves the original key available after a client restart.
func reviewedShellKey(ctx context.Context, path string, inc api.StoreIncarnation) (api.OperationKey, bool, error) {
	lock, err := privatefile.Lock(ctx, filepath.Join(filepath.Dir(path), "lock"))
	if err != nil {
		return api.OperationKey{}, false, err
	}
	defer lock.Close()
	raw, err := privatefile.Read(path, 128)
	if err == nil {
		k, ok := api.ParseOperationKey(string(raw))
		if !ok {
			return k, false, errors.New("unreadable reviewed shell operation")
		}
		return k, true, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return api.OperationKey{}, false, err
	}
	k := api.OperationKey{Incarnation: inc, ID: api.NewUUID()}
	if !k.Valid() {
		return k, false, errors.New("host authority unavailable")
	}
	return k, false, privatefile.WriteAuthority(path, []byte(k.String()))
}

func acknowledgeReviewedShell(ctx context.Context, path string, key api.OperationKey) {
	lock, err := privatefile.Lock(ctx, filepath.Join(filepath.Dir(path), "lock"))
	if err != nil {
		return
	}
	defer lock.Close()
	if raw, err := privatefile.Read(path, 128); err == nil && string(raw) == key.String() {
		_ = os.Remove(path) // justify-ignore-error: retention permits a later read of the same confirmed operation.
	}
}

func (p *passageView) linkCurrent(v *linkedFileView) bool {
	q := v.source.Live
	b := p.selectedLiveBlock()
	return q != nil && q.Detail != nil && b != nil && b.Detail != nil && *q.Detail == *b.Detail &&
		p.ref.Machine == v.source.Machine && p.latest.Epoch == q.Epoch && *p.latest.Conversation == *q.Conversation && slices.Contains(b.LinkedFiles, v.source.Link)
}
