package sessionui

import (
	"cmp"
	"slices"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type sendContract interface{ sendContract() }

type contractChild struct{}
type contractDetached struct{ scope draftScope }
type contractInFlight struct {
	scope   draftScope
	claimed bool
}
type contractEmpty struct {
	scope          draftScope
	next           effect
	toggle         toggle
	slash, history bool
	suggestion     *api.ReviewPromptSuggestion
}
type contractBlocked struct {
	scope           draftScope
	reason, recover string
	toggle          toggle
}
type contractReady struct {
	scope      draftScope
	enter, tab effect
	toggle     toggle

	command draftCommand
	fresh   bool
	arg     string
	offer   *api.ReviewAvailableAction
	compact string
	threads []api.ReviewThreadReference
}

func (contractChild) sendContract()    {}
func (contractDetached) sendContract() {}
func (contractInFlight) sendContract() {}
func (contractEmpty) sendContract()    {}
func (contractBlocked) sendContract()  {}
func (contractReady) sendContract()    {}

func (c contractReady) keyEffect(mode string) effect {
	if mode == "queue" {
		return c.tab
	}
	return c.enter
}

func (c contractReady) compactionFor(mode string) string {
	if c.keyEffect(mode) == effectCompactSend {
		return c.compact
	}
	return ""
}

func (c contractReady) stillDelivers(mode, compact string) bool {
	switch c.keyEffect(mode) {
	case effectSend, effectSendFresh, effectSteer, effectQueueFresh, effectCompactSend, effectQueue, effectRunGoal, effectRunCompact:
		return c.compactionFor(mode) == compact
	}
	return false
}

type draftScope int

const (
	scopeMain draftScope = iota
	scopeNote
)

type effect int

const (
	effectNone effect = iota
	effectSend
	effectSendFresh
	effectSteer
	effectQueueFresh
	effectCompactSend
	effectQueue
	effectRunGoal
	effectRunCompact
	effectOpenAside
	effectClearNext
	effectOpenUsage
	effectOpenFeedback
	effectCheckDelivery
)

type toggle int

const (
	toggleNone toggle = iota
	toggleKeepFullHistory
	toggleCompactFirst
	toggleCancelFresh
)

type draftCommand int

const (
	commandNone draftCommand = iota
	commandAside
	commandClear
	commandUsage
	commandFeedback
	commandGoal
	commandCompact
)

type composerDraft struct {
	words []api.ReviewSegment
	files []passageAttachment
	refs  []api.ReviewThreadReference
}

func (p *passageView) composerDraft() composerDraft {
	words, _ := p.editorText()
	if words == &p.local.FollowUp {
		return composerDraft{words: *words, files: p.local.FollowAttachments}
	}
	if h := p.historyCycle; h != nil && h.draft != nil {
		// Adopting the preview parks the files and references of the old draft.
		return composerDraft{words: *words}
	}
	return composerDraft{*words, *p.composerAttachments(p.note), *p.threadReferences(p.note)}
}

func (p *passageView) draftCommand(d composerDraft) (draftCommand, string) {
	if p.latest.EnvironmentID != "" {
		if question, ok := sideChatQuestion(d.words); ok {
			return commandAside, question
		}
	}
	if p.clearCommand(d) {
		return commandClear, ""
	}
	plain := d.plainText()
	if p.latest.Conversation != nil {
		if p.browser != nil && strings.EqualFold(api.TrimPromptText(plain), "/usage-limits") {
			return commandUsage, ""
		}
		if strings.EqualFold(p.latest.Conversation.Provider, "codex") {
			if reason, ok := api.ComposerFeedbackReason(plain); ok {
				return commandFeedback, reason
			}
		}
	}
	if api.IsGoalCommand(plain) {
		return commandGoal, ""
	}
	if api.IsCompactCommand(plain) {
		return commandCompact, ""
	}
	return commandNone, ""
}

func (p *passageView) plainComposerText() string { return p.composerDraft().plainText() }

func (d composerDraft) plainText() string {
	if len(d.files)+len(d.refs) != 0 {
		return ""
	}
	if len(d.words) == 1 && d.words[0].Text != nil {
		return *d.words[0].Text
	}
	var text strings.Builder
	for _, segment := range d.words {
		if segment.Text == nil {
			return ""
		}
		text.WriteString(*segment.Text)
	}
	return text.String()
}

func (p *passageView) composerContract() sendContract {
	if p.child != nil {
		return contractChild{}
	}
	scope := scopeMain
	if p.note {
		scope = scopeNote
	}
	if !p.legacyActionsAllowed() {
		return contractBlocked{scope: scope, reason: "waiting for a fresh session list"}
	}
	switch {
	case p.sending || p.local.Switch != nil || p.editorTransferPending():
		return contractInFlight{scope: scope}
	case p.local.Delivery != nil:
		return contractReady{scope: scope, enter: effectCheckDelivery}
	}
	if !p.note {
		switch {
		case p.local.WaitUnknown:
			c := contractBlocked{scope: scope, reason: "delivery outcome unknown"}
			if p.canStartFreshDraft() {
				c.recover = "option+u fresh draft"
			}
			return c
		case p.local.Conflict:
			c := contractBlocked{scope: scope, reason: "draft changed elsewhere"}
			if p.canReapplyEditor() {
				c.reason += " · choose restore-edit in commands"
			}
			return c
		case p.latest.Editor != nil && p.latest.Editor.PendingClaimed:
			return contractInFlight{scope: scope, claimed: true}
		case p.local.WaitRevision != 0 || p.sendAfterEdit != nil:
			return contractInFlight{scope: scope}
		}
	}
	if !p.workCurrent {
		return contractDetached{scope}
	}
	draft := p.composerDraft()
	if len(draft.words)+len(draft.files) == 0 {
		empty := contractEmpty{scope: scope, slash: !p.note && len(draft.refs) == 0}
		switch next := p.deliveryContract(scope, composerDraft{}).(type) {
		case contractReady:
			empty.next, empty.toggle = next.enter, next.toggle
		case contractBlocked:
			empty.toggle = next.toggle
		}
		if h := p.historyHint; h != nil && p.canCycleHistory() && p.workScope(h.target, h.epoch) && p.latest.Editor.Revision == p.local.Revision {
			empty.history = true
		}
		if p.historyCycle == nil {
			empty.suggestion = p.promptSuggestion()
		}
		return empty
	}
	return p.deliveryContract(scope, draft)
}

func (p *passageView) deliveryContract(scope draftScope, draft composerDraft) sendContract {
	command, arg := p.draftCommand(draft)
	fresh := p.freshDelivery(command)
	recovery := toggleNone
	if fresh {
		recovery = toggleCancelFresh
	}
	blocked := func(reason, recover string) contractBlocked {
		return contractBlocked{scope: scope, reason: reason, recover: recover, toggle: recovery}
	}
	if !p.candidatePage() || p.latest.Target == nil {
		return blocked("message controls unavailable", "")
	}
	if len(draft.files) != 0 {
		now := p.now()
		for _, file := range draft.files {
			if err := file.stashUsable(p.latest.EnvironmentID, now); err != nil {
				return blocked(err.Error(), ""+attachmentChord+" reattach file")
			}
		}
	}
	ready := contractReady{scope: scope, command: command, arg: arg}
	if command == commandAside {
		if problem := p.sideChatProblem(draft); problem != "" {
			return blocked(problem, "")
		}
		ready.enter = effectOpenAside
		return ready
	}
	if problem := composerProblem(draft.words); problem != "" {
		return blocked(problem, "")
	}
	switch command {
	case commandClear:
		if problem := p.clearProblem(); problem != "" {
			return blocked(problem, "")
		}
		ready.enter = effectClearNext
		return ready
	case commandUsage:
		ready.enter = effectOpenUsage
		return ready
	case commandFeedback:
		if p.local.WorkReceipt != nil {
			return blocked("inspect the pending control first", "")
		}
		for i := range p.latest.AvailableActions {
			offer := &p.latest.AvailableActions[i]
			if offer.Operation == "feedback.upload" && offer.Reason == "" {
				ready.enter, ready.offer = effectOpenFeedback, offer
				return ready
			}
		}
		return blocked("feedback unavailable for this codex session", "")
	case commandGoal:
		if !slices.Contains(p.latest.Capabilities, api.ReviewComposerGoalCapability) {
			return blocked("this session cannot run a typed /goal command", "")
		}
	case commandCompact:
		if !slices.Contains(p.latest.Capabilities, api.ReviewComposerCompactionCapability) {
			return blocked("this session cannot run a typed /compact command", "")
		}
	}
	if fresh && !slices.Contains(p.latest.Capabilities, api.ReviewFreshContextCapability) {
		return blocked("fresh context unavailable", "")
	}
	direct, directReason := p.deliveryMode("direct", command, fresh)
	queue, queueReason := p.deliveryMode("queue", command, fresh)
	if !direct && !queue {
		if p.showsPendingApproval() {
			if directReason == "dialog" {
				directReason = ""
			}
			if queueReason == "dialog" {
				queueReason = ""
			}
			if directReason == "" && queueReason == "" {
				return blocked("", "")
			}
		}
		return blocked(cmp.Or(modeUnavailableLabel(cmp.Or(directReason, queueReason)), "message controls unavailable"), "")
	}
	if recalled := p.recalledMainInput(p.note); recalled != nil && len(recalled.ThreadReferences) == 0 && !recalled.FreshContext {
		return blocked("recalled thread selection is unavailable", "")
	}
	ready.threads = matchingThreadReferences(draft.words, draft.refs)
	if len(ready.threads) != 0 && !p.canReferenceThreads() {
		return blocked("thread references unavailable in this conversation", "")
	}
	if len(draft.files) != 0 {
		parts := attachmentDescriptors(draft.files)
		if problem := api.ReviewAttachmentLimitError(p.latest.Target.Foreground.Provider, parts); problem != "" {
			return blocked(problem, ""+attachmentChord+" attachments")
		}
		direct = direct && p.attachmentsFit("direct", draft.files)
		queue = queue && p.attachmentsFit("queue", draft.files)
		if !direct && !queue {
			return blocked("attachments cannot be sent here", ""+attachmentChord+" attachments")
		}
		if !p.note && (p.latest.Editor == nil || p.latest.Editor.Pending != "" || p.latest.Editor.UnknownAction != "") {
			return blocked("check the current draft delivery before sending", "")
		}
	}
	busy := p.latest.CurrentRoot != ""
	if direct {
		thread, offer := p.returnCompaction(command)
		switch {
		case command == commandGoal:
			ready.enter = effectRunGoal
		case command == commandCompact:
			ready.enter = effectRunCompact
		case offer != nil && !p.keepsHistory(thread, offer.Item):
			ready.enter, ready.toggle, ready.compact = effectCompactSend, toggleKeepFullHistory, offer.Item
		case offer != nil:
			ready.enter, ready.toggle = effectSend, toggleCompactFirst
		case busy && fresh:
			ready.enter = effectQueueFresh
		case busy:
			ready.enter = effectSteer
		case fresh:
			ready.enter = effectSendFresh
		default:
			ready.enter = effectSend
		}
	}
	if queue && (busy || !direct) {
		ready.tab = effectQueue
	}
	if fresh {
		ready.fresh, ready.toggle = true, toggleCancelFresh
	}
	return ready
}
