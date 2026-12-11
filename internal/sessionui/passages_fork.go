package sessionui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
)

type passageForkResult struct {
	ID             string                 `json:"id"`
	Profile        string                 `json:"profile"`
	CWD            string                 `json:"cwd"`
	Conversation   api.ReviewConversation `json:"conversation"`
	RestoreArchive bool                   `json:"restoreArchive,omitempty"`
	Trust          *workspaceApproval     `json:"trust,omitempty"`
	Opening        bool                   `json:"opening,omitempty"`
}

func forkResult(pending *passageWorkReceipt, receipt api.ReviewReceipt, cwd string) *passageForkResult {
	source := pending.Target
	provider := source.Foreground.Provider
	if receipt.State != "applied" || pending.Action.TargetID != source.Thread ||
		!api.ValidSHA256(source.Account) || source.Profile == "" {
		return nil
	}
	id, target := pending.ID, receipt.NativeID
	restore := pending.Action.Operation == "thread.archive"
	switch pending.Action.Operation {
	case "thread.fork", "thread.side", "thread.change_cwd", "thread.archive":
		if provider != "Codex" {
			return nil
		}
	case "fork_conversation":
		if provider != "Claude" {
			return nil
		}
	default:
		return nil
	}
	if restore {
		if !strings.HasPrefix(target, "codex-rpc/") || !api.ValidUUID(source.Thread) {
			return nil
		}
		id, target = newUUID(), source.Thread
	} else if pending.Action.Operation == "thread.change_cwd" {
		if json.Unmarshal(pending.Action.Arguments["cwd"], &cwd) != nil || !filepath.IsAbs(cwd) {
			return nil
		}
		if target == "codex-cwd/new" {
			target = ""
		} else if !api.ValidUUID(target) || target == source.Thread {
			return nil
		}
	} else if !api.ValidUUID(target) || target == source.Thread {
		return nil
	}
	return &passageForkResult{ID: id, Profile: source.Profile, CWD: cwd, RestoreArchive: restore,
		Conversation: api.ReviewConversation{Provider: provider, Account: source.Account, Thread: target}}
}

func (p *passageView) askFork() tea.Cmd {
	fork := p.local.Fork
	if p.workBusy || fork == nil {
		return nil
	}
	if fork.Opening {
		return p.openFork() // Observe the original launch key.
	}
	verb := "open conversation result"
	perform := p.openFork
	evidence := fork.Profile + " · " + fork.CWD
	var trust workspaceApproval
	if fork.Conversation.Provider == "Claude" {
		if fork.Trust == nil || fork.Trust.State == "unknown" {
			return p.checkForkWorkspace(fork, false)
		}
		trust = *fork.Trust
		if !trust.matches(fork.Profile, fork.Conversation.Account, fork.CWD, fork.ID) {
			p.fail("workspace decision changed · reopen the result")
			return nil
		}
		if trust.State == "needs_approval" {
			verb = "trust workspace"
			evidence = fork.Profile + " · " + trust.Target.Root
			if trust.Target.Scope == "session" {
				evidence = "this launch · " + evidence
			}
			perform = func() tea.Cmd { return p.checkForkWorkspace(fork, true) }
		} else if !trust.ready() {
			p.fail(defaultLabel(trust.Reason, "workspace approval refused"))
			return nil
		}
	}
	id, profile, cwd, conversation, archive := fork.ID, fork.Profile, fork.CWD, fork.Conversation, fork.RestoreArchive
	p.askInBar(&question{verb: verb, check: func(*model) barFacts {
		if p.local.Fork != fork || fork.ID != id || fork.Profile != profile || fork.CWD != cwd ||
			fork.Conversation != conversation || fork.RestoreArchive != archive || p.workBusy || fork.Opening ||
			conversation.Provider == "Claude" && (fork.Trust == nil || *fork.Trust != trust) {
			return barFacts{ended: statusFailure{"conversation result changed · choose it again"}}
		}
		return barFacts{subject: conversation.Thread, evidence: []string{evidence}, grant: id}
	}, perform: func(*model) tea.Cmd { return perform() }})
	return nil
}

func (p *passageView) openFork() tea.Cmd {
	fork := p.local.Fork
	if p.workBusy || fork == nil {
		return nil
	}
	host, err := machine.Parse(p.ref.Machine)
	if err != nil {
		p.workNotice, p.workNoticeFailed = "fork host unavailable", true
		return nil
	}
	observe := fork.Opening
	cwd := fork.CWD
	if fork.Conversation.Provider == "Claude" && !observe {
		if fork.Trust == nil {
			return p.checkForkWorkspace(fork, false)
		}
		if !fork.Trust.ready() || !fork.Trust.matches(fork.Profile, fork.Conversation.Account, fork.CWD, fork.ID) {
			return nil
		}
		fork.Opening = true
		if !p.persist() {
			fork.Opening = false
			p.workNotice, p.workNoticeFailed = p.resultText()
			return nil
		}
		cwd = fork.Trust.Target.CWD
	}
	p.workBusy = true
	p.workNotice, p.workNoticeFailed = "opening conversation result…", false
	var conversation *api.ReviewConversation
	if fork.Conversation.Thread != "" {
		conversation = &fork.Conversation
	}
	request := fleetclient.Request{Operation: "start", Interface: api.LaunchManaged, ID: fork.ID, MachineID: host,
		Profile: fork.Profile, CWD: cwd, Conversation: conversation, Observe: observe,
		RestoreArchive: fork.RestoreArchive, ExpectedAccount: fork.Conversation.Account}
	return func() tea.Msg {
		event := passageOpened{from: p, forkID: fork.ID, profile: fork.Profile,
			name: "conversation", cwd: fork.CWD, conversation: conversation}
		result := p.client.Execute(p.ctx, request)
		launch, ok := result.Value.(fleetclient.ManagedLaunch)
		if !request.Observe && (ok && launch.State == "unknown" ||
			fork.Conversation.Provider == "Claude" && result.Error != nil && result.Error.Dispatch == "unknown") {
			request.Observe = true
			result = p.client.Execute(p.ctx, request)
		}
		switch launch, ok := result.Value.(fleetclient.ManagedLaunch); {
		case result.Error != nil:
			event.forkNotSent = !request.Observe && result.Error.Dispatch == "not_sent"
			event.err = result.Error
		case ok && (launch.State == "created" || launch.State == "reattached"):
			event.ref = launch.Ref.Reference
		case ok && launch.State == "unknown":
			event.err = fmt.Errorf("launch pending · open again to check")
		case ok && launch.Reason != "":
			event.err = fmt.Errorf("launch %s · %s", launch.State, launch.Reason)
		default:
			event.err = fmt.Errorf("launch pending · open again to check")
		}
		return event
	}
}

type forkTrustResponse struct {
	view    *passageView
	fork    *passageForkResult
	result  *workspaceApproval
	problem string
}

func (p *passageView) checkForkWorkspace(fork *passageForkResult, grant bool) tea.Cmd {
	host, err := machine.Parse(p.ref.Machine)
	if p.workBusy || err != nil || fork.Opening {
		return nil
	}
	client, ctx := p.client, p.ctx
	if fork.Trust == nil {
		p.workBusy, p.workNotice, p.workNoticeFailed = true, "checking the selected workspace…", false
		profile, account, cwd, id := fork.Profile, fork.Conversation.Account, fork.CWD, fork.ID
		return func() tea.Msg {
			trust, problem := inspectWorkspace(ctx, client.Execute, host, profile, account, cwd, id, true, false)
			return forkTrustResponse{p, fork, trust, problem}
		}
	}
	approval := *fork.Trust
	if !approval.matches(fork.Profile, fork.Conversation.Account, fork.CWD, fork.ID) ||
		grant && approval.State != "needs_approval" || !grant && approval.State != "unknown" {
		return nil
	}
	fork.Trust.State = "unknown"
	if !p.persist() {
		fork.Trust.State = approval.State
		p.workNotice, p.workNoticeFailed = p.resultText()
		return nil
	}
	p.workBusy, p.workNotice, p.workNoticeFailed = true, "checking the workspace decision…", false
	return func() tea.Msg {
		outcome := approval.observe(ctx, client.Execute, host, grant)
		return forkTrustResponse{view: p, fork: fork, result: &outcome}
	}
}
