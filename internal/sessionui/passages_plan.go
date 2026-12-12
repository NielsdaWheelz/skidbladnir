package sessionui

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type passagePlan struct {
	selected api.ReviewItemDetail
	export   *api.ReviewPlanExport
}

type passagePlanDownloaded struct {
	statusOperation
	view   *passageView
	detail *passageDetail
	path   string
	err    error
}

func (p *passageView) planCurrent() bool {
	return p.workCurrent && p.latest.Conversation != nil && *p.latest.Conversation == p.detail.conversation && p.latest.Epoch == p.detail.epoch
}

func (p *passageView) canSavePlan() bool {
	return p.detailProblem() == "" && p.legacyActionsAllowed() && p.latest.WorkspaceCWD != "" && p.latest.Target != nil && !p.localUnavailable && slices.ContainsFunc(p.latest.AvailableActions, func(offer api.ReviewAvailableAction) bool {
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

func (p *passageView) askPlanSave() {
	detail, plan := p.detail, p.detail.plan
	selected, export := plan.selected, *plan.export
	target, epoch := *p.latest.Target, detail.epoch
	workspace, environment := p.latest.WorkspaceCWD, p.latest.EnvironmentID
	host := p.ref.Machine
	for _, machine := range p.client.Machines() {
		if machine.Handle == host {
			host = machine.Label
			break
		}
	}
	input := readerQuery(export.Filename, 4096)
	input.format = barValue
	path := &slot{kind: textSlot, label: "path", input: &input}
	q := &question{verb: "save plan", slot: path, destructive: true}
	q.check = func(*model) barFacts {
		if p.detail != detail || detail.plan != plan || plan.selected != selected || plan.export == nil || *plan.export != export ||
			p.latest.WorkspaceCWD != workspace || p.latest.EnvironmentID != environment || !p.workScope(target, epoch) || !p.canSavePlan() {
			return barFacts{ended: statusFailure{"plan or workspace changed · open save again"}}
		}
		facts := barFacts{evidence: []string{host + ":" + workspace + " · replaces any existing file"}}
		value := path.text()
		switch {
		case p.local.WorkReceipt != nil || p.workBusy:
			facts.why = "check the previous control result first"
		case !filepath.IsLocal(value) || value == "." || filepath.Clean(value) != value ||
			strings.TrimSpace(value) != value:
			facts.why = "enter a relative workspace path"
		}
		return facts
	}
	q.perform = func(*model) tea.Cmd {
		item, _ := json.Marshal(selected)
		destination, _ := json.Marshal(path.text())
		cmd := p.startWorkControl(target, epoch, api.ReviewAction{Operation: "plan.save", Arguments: map[string]json.RawMessage{"detail": item, "path": destination}})
		p.result(p.workNotice, p.workNoticeFailed)
		return cmd
	}
	p.askInBar(q)
}

func (p *passageView) planKeys() string {
	if p.detailProblem() != "" || p.detail.plan.export == nil {
		return "esc back"
	}
	hint := "c copy · d download · esc back"
	if p.canSavePlan() {
		hint += " · s save to workspace"
	}
	if p.selectedPlanReceipt() != nil {
		hint += " · r check receipt"
	}
	return hint
}

func (p *passageView) planKey(key tea.KeyPressMsg) (bool, tea.Cmd) {
	detail, plan := p.detail, p.detail.plan
	if !p.planCurrent() || plan.export == nil {
		return false, nil
	}
	switch key.String() {
	case "c":
		return true, p.browser.status.copy(p.ctx, plan.export.Markdown, "plan")
	case "d":
		export := *plan.export
		operation := p.browser.status.beginEffect()
		return true, func() tea.Msg {
			path, err := downloadPlan(export)
			return passagePlanDownloaded{operation, p, detail, path, err}
		}
	case "s":
		if p.canSavePlan() {
			if p.local.WorkReceipt != nil || p.workBusy {
				p.fail("a control is pending · return to chat for check control result")
				return true, nil
			}
			p.askPlanSave()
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
