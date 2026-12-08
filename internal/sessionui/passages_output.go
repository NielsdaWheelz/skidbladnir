package sessionui

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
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

func (p *passageView) paintOutputActions(stage func(int, string)) {
	a := p.outputActions
	heading := fmt.Sprintf("output actions · %d of %d", a.row+1, a.count())
	if a.count() > 1 && len(a.block.LinkedFiles) > 0 {
		heading += " · ↑↓"
	}
	stage(2, heading)
	var title, text, action string
	if a.row < len(a.block.Templates) {
		t := a.block.Templates[a.row]
		title, text, action = t.Label, t.Text, "ctrl+y use template"
	} else if a.row >= len(a.block.Templates)+len(a.block.ShellCommands) {
		link := a.block.LinkedFiles[a.row-len(a.block.Templates)-len(a.block.ShellCommands)]
		title, text, action = "linked file", link.Label, "enter inspect file"
	} else {
		b := a.block.ShellCommands[a.row-len(a.block.Templates)]
		title, text, action = b.Checkout, b.Command, "enter run in terminal"
	}
	paragraphs := []string{title, "", text}
	if a.block.LinkedFileNotice != "" {
		paragraphs = append(paragraphs, "", a.block.LinkedFileNotice)
	}
	lines := wrappedParagraphs(paragraphs, p.textW)
	room := max(1, p.height-7)
	a.top = min(a.top, max(0, len(lines)-room))
	for i, line := range lines[a.top:min(len(lines), a.top+room)] {
		stage(4+i, line)
	}
	hint := action + " · esc back"
	if a.count() > 1 && len(a.block.LinkedFiles) == 0 {
		hint += " · ↑↓ choose"
	}
	if len(lines) > room {
		hint += " · pgup/pgdn read"
	}
	p.paintModalFooter(stage, hint)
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
	case "pgup":
		a.top = max(0, a.top-max(1, p.height-7))
	case "pgdown":
		a.top += max(1, p.height-7)
	case "ctrl+y", "enter":
		// Inserting focuses the composer. Repeating its key must never submit the draft.
		template := a.row < len(a.block.Templates)
		if template != (key == "ctrl+y") {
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
			} else {
				b := a.block.ShellCommands[a.row-len(a.block.Templates)]
				if slices.Contains(current.ShellCommands, b) {
					return p.runOutputShell(api.ReviewShellRun{Target: a.target, Epoch: a.epoch, Block: b})
				}
			}
		}
		p.fail("this output changed · select it again")
	}
	return nil
}

func (p *passageView) runOutputShell(request api.ReviewShellRun) tea.Cmd {
	if p.live == nil || p.browser == nil {
		p.fail("reopen the live conversation to run this command")
		return nil
	}
	source := *p.live
	peer := p.browser.peerIndex(source.Address.Host)
	if peer < 0 || p.browser.peers[peer].LifecycleAuthority == nil {
		p.fail("host authority unavailable · refresh the conversation")
		return nil
	}
	caps := *p.browser.peers[peer].LifecycleAuthority
	b, managed := source.Binding.(api.ManagedBinding)
	if !source.Valid() || !managed || b.Epoch != request.Epoch || b.Conversation != request.Target.Thread || b.Account.Scope() != request.Target.Account || caps.Host != source.Address.Host || caps.Enrollment != source.Address.Enrollment {
		p.fail("command source changed · reopen the live conversation")
		return nil
	}
	q := api.ReviewedShell{Source: source, Run: request}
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
		key, existing, err := reviewedShellKey(d.ctx, path, caps.StoreIncarnation)
		if err != nil {
			event.err = err
			return event
		}
		var r api.ReviewedShellReceipt
		put := !existing
		if existing {
			r, err = p.client.ReviewedShell(d.ctx, source.Address, key, nil)
			var f *fleetclient.Failure
			put = key.Incarnation == caps.StoreIncarnation && (err == nil && !r.Historical && !r.Paused && r.Input == "pending" || errors.As(err, &f) && f.Code == "OperationUnobserved")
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
		if key.Incarnation != caps.StoreIncarnation && errors.As(err, &missing) && missing.Code == "OperationUnobserved" {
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
