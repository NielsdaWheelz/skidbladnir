package agentcontrol

import (
	"github.com/NielsdaWheelz/skidbladnir/internal/agentruntime"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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
// grammar order. A grammar returns a reading, never a status, so only detect
// chooses the reason and every detection is a valid successful terminal status.
type reading struct {
	activity         api.Activity
	activityCause    unknownCause // given only when activity is unknown
	interaction      api.Interaction
	interactionCause unknownCause // given only when interaction is unknown
	composer         composer

	notice string // the latest turn's abnormal end; zero is none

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

func readProvider(provider agentruntime.Provider, parsed screen) reading {
	switch provider {
	case agentruntime.ProviderCodex:
		return detectCodex(parsed)
	case agentruntime.ProviderClaude:
		return detectClaude(parsed)
	}
	return unknownReading(causeUnrecognized)
}

// The stock screen has more dialog types than the managed decision protocol.
// A terminal dialog remains an observation and never issues a decision receipt.
func (read reading) status() api.TerminalStatus {
	activity, interaction := read.activity, read.interaction
	switch interaction {
	case "confirmation", "input", "setup":
		interaction = api.InteractionQuestion
	}
	if (activity == api.ActivityIdle || activity == api.ActivityWorking) && (interaction == api.InteractionNone || interaction.Request()) {
		return api.TerminalStatus{Activity: activity, Interaction: interaction, Source: api.SourceTerminal, Reason: api.ReasonRecognized}
	}
	return api.UnknownStatus(api.ReasonLayoutUnknown)
}
