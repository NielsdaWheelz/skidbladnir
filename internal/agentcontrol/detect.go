package agentcontrol

import (
	"cmp"

	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessionselection"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

// composer says whether guarded send may paste into the ordinary composer. Its
// zero value is unknown, so a grammar that never establishes it refuses send;
// a known value names its rule suffix.
type composer string

const (
	composerUnknown composer = ""
	composerEmpty   composer = "empty"   // the ordinary composer shows only its placeholder
	composerDraft   composer = "draft"   // the ordinary composer holds input
	composerBlocked composer = "blocked" // the ordinary composer visibly refuses ordinary input
)

// reading is what one grammar read on a screen: each dimension's value, or the
// cause it stayed unknown; the composer; and the rules that decided them, in
// grammar order. The reason reports how much the screen established.
type reading struct {
	source           api.StatusSource
	reason           api.StatusReason // provider lookup failure or disagreement with the screen
	activity         api.Activity
	activityCause    unknownCause // given only when activity is unknown
	interaction      api.Interaction
	interactionCause unknownCause // given only when interaction is unknown
	composer         composer
	selection        sessionselection.Selection

	notice api.Notice // the latest turn's abnormal end; zero is none

	rules []string
}

// unknownReading is a reading that classified neither dimension, for cause.
func unknownReading(cause unknownCause) reading {
	return reading{activity: api.ActivityUnknown, activityCause: cause, interaction: api.InteractionUnknown, interactionCause: cause}
}

// unknownCause says why a dimension stayed unknown.
type unknownCause uint8

const (
	causeUnrecognized unknownCause = iota // no rule classified it
	causeClipped                          // a row its rule needed was absent
	causeConflict                         // its decisive evidence disagreed
)

func readProvider(provider agentruntime.Provider, frame tmux.PaneObservation) reading {
	parsed := parseScreen(frame)
	switch provider {
	case agentruntime.ProviderCodex:
		read := detectCodex(parsed)
		if frame.Codex.Diagnostic != "" {
			read.rules = append(read.rules, frame.Codex.Diagnostic)
		}
		if frame.Codex.Main == "" && frame.Codex.Dialog == "" {
			return read
		}
		read.source = api.SourceCodexPane
		var request api.Interaction
		switch frame.Codex.Main {
		case tmux.CodexWorking:
			read.activity = api.ActivityWorking
			read.rules = append(read.rules, "codex.pane.working")
		case tmux.CodexIdle, tmux.CodexDone:
			read.activity = api.ActivityIdle
			read.rules = append(read.rules, "codex.pane."+string(frame.Codex.Main))
		case tmux.CodexError:
			read.notice = api.NoticeError
			read.rules = append(read.rules, "codex.pane.error")
		case tmux.CodexPermission, tmux.CodexQuestion:
			request = api.Interaction(frame.Codex.Main)
		case tmux.CodexAuth:
			request = api.InteractionSetup
		}
		request = cmp.Or(api.Interaction(frame.Codex.Dialog), request)
		if request != "" && !read.interaction.Request() {
			read.interaction = request
			read.rules = append(read.rules, "codex.pane."+string(request))
		}
		return read
	case agentruntime.ProviderClaude:
		return detectClaude(parsed)
	}
	return unknownReading(causeUnrecognized)
}

// Screen evidence is independent across dimensions. A dialog can cover the
// turn indicator while still proving a request for input.
func (read reading) status() api.TerminalStatus {
	activityUnknown, interactionUnknown := read.activity == api.ActivityUnknown, read.interaction == api.InteractionUnknown
	reason := api.ReasonRecognized
	switch {
	case activityUnknown && read.activityCause == causeConflict || interactionUnknown && read.interactionCause == causeConflict:
		reason = api.ReasonEvidenceConflict
	case activityUnknown && read.activityCause == causeClipped || interactionUnknown && read.interactionCause == causeClipped:
		reason = api.ReasonEvidenceClipped
	case activityUnknown && interactionUnknown:
		reason = api.ReasonLayoutUnknown
	case activityUnknown || interactionUnknown:
		reason = api.ReasonPartial
	}
	return api.TerminalStatus{Activity: read.activity, Interaction: read.interaction, Notice: read.notice, Source: cmp.Or(read.source, api.SourceScreen), Reason: cmp.Or(read.reason, reason)}
}
