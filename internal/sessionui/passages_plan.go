package sessionui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/charmbracelet/x/ansi"
)

type passagePlan struct {
	selected api.ReviewItemDetail
	export   *api.ReviewPlanExport
	path     string
	editing  bool
}

type passagePlanDownloaded struct {
	view   *passageView
	detail *passageDetail
	path   string
	err    error
}

func (p *passageView) detailLabel(prefix string) string {
	if b := p.selectedDetailBlock(); b != nil {
		if b.IsProposedPlan() {
			return prefix + "proposed plan"
		}
		if len(b.Figures) == 1 && b.Figures[0].Kind == "html" {
			return p.figureLabel(prefix, *b.Detail, b.Figures[0])
		}
		if len(b.Figures) > 0 {
			return prefix + fmt.Sprintf("item details · %d %s", len(b.Figures), figureCountLabel(b.Figures))
		}
	}
	return prefix + "item details"
}

func (p *passageView) planCurrent() bool {
	return p.workCurrent && p.latest.Conversation != nil && *p.latest.Conversation == p.detail.conversation && p.latest.Epoch == p.detail.epoch
}

func (p *passageView) canSavePlan() bool {
	return p.planCurrent() && p.latest.WorkspaceCWD != "" && p.latest.Target != nil && !p.localUnavailable && slices.ContainsFunc(p.latest.AvailableActions, func(offer api.ReviewAvailableAction) bool {
		return offer.Operation == "plan.save" && offer.Target == "" && offer.Reason == ""
	})
}

func (p *passageView) selectedPlanReceipt() *passageWorkReceipt {
	receipt := p.local.WorkReceipt
	if receipt == nil || p.detail == nil || p.detail.plan == nil || p.latest.Target == nil ||
		receipt.Action.Operation != "plan.save" || receipt.Target != *p.latest.Target || receipt.Epoch != p.detail.epoch {
		return nil
	}
	var selected api.ReviewItemDetail
	if json.Unmarshal(receipt.Action.Arguments["detail"], &selected) != nil || selected != p.detail.plan.selected {
		return nil
	}
	return receipt
}

func (p *passageView) paintPlan(stage func(int, string)) {
	detail, plan := p.detail, p.detail.plan
	stage(2, "proposed plan")
	hint := "esc back"
	switch {
	case !p.planCurrent():
		stage(4, "conversation changed")
	case detail.problem != "":
		stage(4, displaytext.SingleLine(detail.problem))
	case plan.export == nil:
		stage(4, "opening proposed plan…")
	case plan.editing:
		stage(4, "save plan to workspace")
		width := max(1, p.textW)
		row := 6
		for _, line := range strings.Split(ansi.Hardwrap("an existing file at this path will be replaced.", width, true), "\n") {
			stage(row, line)
			row++
		}
		host := p.ref.Machine
		for _, machine := range p.client.Machines() {
			if machine.Handle == host {
				host = machine.Label
				break
			}
		}
		for _, line := range strings.Split(ansi.Hardwrap("workspace  "+displaytext.SingleLine(host+":"+p.latest.WorkspaceCWD), width, true), "\n") {
			if row >= p.height-7 {
				break
			}
			stage(row, line)
			row++
		}
		row++
		columns := max(1, width-2)
		field := []string{""}
		for component := range strings.SplitAfterSeq(displaytext.SingleLine(plan.path), "/") {
			last := len(field) - 1
			if field[last] != "" && ansi.StringWidth(field[last]+component) > columns {
				field = append(field, "")
				last++
			}
			pieces := strings.Split(ansi.Hardwrap(component, columns, true), "\n")
			field[last] += pieces[0]
			field = append(field, pieces[1:]...)
		}
		prefix := "> "
		if available := max(1, p.height-3-row); len(field) > available {
			field = field[len(field)-available:]
			prefix = "… "
		}
		for i, line := range field {
			stage(row+i, prefix+line)
			prefix = "  "
		}
		hint = "enter save · ctrl+u clear · esc cancel"
	default:
		p.paintDetailText(plan.export.Markdown, stage)
		hint = "c copy plan · d download markdown"
		if p.canSavePlan() {
			hint += " · s save to workspace"
		}
		if p.selectedPlanReceipt() != nil {
			hint += " · r check receipt"
		}
		hint += " · esc back"
	}
	hints := strings.Split(ansi.Wordwrap(hint, max(1, p.textW), ""), "\n")
	for i, line := range hints {
		stage(p.height-1-len(hints)+i, line)
	}
	stage(p.height-1, displaytext.SingleLine(p.notice))
}

func (plan *passagePlan) typePath(text string) {
	if !strings.ContainsFunc(text, displaytext.IsControl) && len(plan.path)+len(text) <= 4096 {
		plan.path += text
	}
}

func (p *passageView) planKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	detail, plan := p.detail, p.detail.plan
	if !p.planCurrent() || plan.export == nil {
		return false, nil
	}
	if plan.editing {
		switch key.String() {
		case "esc":
			plan.editing = false
			p.notice = ""
		case "ctrl+u":
			plan.path = ""
		case "backspace":
			_, size := utf8.DecodeLastRuneInString(plan.path)
			plan.path = plan.path[:len(plan.path)-size]
		case "enter":
			path := strings.TrimSpace(plan.path)
			if path == "" {
				p.notice = "enter a relative workspace path"
				return true, nil
			}
			if !p.canSavePlan() {
				p.notice = "save unavailable in this workspace"
				return true, nil
			}
			if p.local.WorkReceipt != nil || p.workBusy {
				p.notice = "a control is pending · return to chat for check control result"
				return true, nil
			}
			selected, _ := json.Marshal(plan.selected)
			destination, _ := json.Marshal(path)
			plan.editing = false
			cmd := p.startWorkControl(*p.latest.Target, p.detail.epoch, api.ReviewAction{Operation: "plan.save", Arguments: map[string]json.RawMessage{"detail": selected, "path": destination}})
			p.notice = p.workNotice
			return true, cmd
		default:
			plan.typePath(key.Key().Text)
		}
		return true, nil
	}
	switch key.String() {
	case "c":
		cmd := viewerCopy(p.ctx, plan.export.Markdown)
		if cmd == nil {
			p.notice = "clipboard unavailable"
		} else {
			p.notice = "copied plan"
		}
		return true, cmd
	case "d":
		export := *plan.export
		return true, func() tea.Msg { path, err := downloadPlan(export); return passagePlanDownloaded{p, detail, path, err} }
	case "s":
		if p.canSavePlan() {
			if p.local.WorkReceipt != nil || p.workBusy {
				p.notice = "a control is pending · return to chat for check control result"
				return true, nil
			}
			plan.editing = true
			if plan.path == "" {
				plan.path = plan.export.Filename
			}
			p.notice = ""
		}
		return true, nil
	case "r":
		if receipt := p.selectedPlanReceipt(); receipt != nil {
			return true, p.workRequest(receipt, false)
		}
	}
	return false, nil
}

func downloadPlan(plan api.ReviewPlanExport) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(home, "Downloads")
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	name := plan.Filename
	if !filepath.IsLocal(name) || filepath.Base(name) != name || filepath.Ext(name) != ".md" {
		return "", errors.New("invalid suggested filename")
	}
	for n := 0; ; n++ {
		filename := name
		if n > 0 {
			filename = fmt.Sprintf("%s (%d).md", strings.TrimSuffix(name, ".md"), n)
		}
		path := filepath.Join(dir, filename)
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, writeErr := file.WriteString(plan.Markdown)
		closeErr := file.Close()
		if err := errors.Join(writeErr, closeErr); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		return path, nil
	}
}
