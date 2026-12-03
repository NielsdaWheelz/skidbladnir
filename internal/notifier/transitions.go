package notifier

import (
	"encoding/base64"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/attention"
	"github.com/NielsdaWheelz/skidbladnir/internal/displaytext"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

type phase string

const (
	quiet    phase = "quiet"
	armed    phase = "armed"
	ready    phase = "ready"
	baseline phase = "baseline"
)

// record is one session lifetime's attention with the owner's acknowledgement.
// Episodes and ready generations are observer revisions, so they only grow.
type record struct {
	Key                  fleetclient.Reference `json:"key"`
	Foreground           *attention.Foreground `json:"foreground,omitempty"`
	ParentRevision       string                `json:"parentRevision,omitempty"`
	Phase                phase                 `json:"phase"`
	ReadyGeneration      int64                 `json:"readyGeneration"`
	AttentionEpisode     int64                 `json:"attentionEpisode"`
	Cause                *cause                `json:"cause,omitempty"`
	HandledEpisode       int64                 `json:"handledEpisode"`
	AckedReadyGeneration int64                 `json:"ackedReadyGeneration"`
}

type cause struct {
	Kind         string              `json:"kind"` // ready | action
	Decision     api.PendingDecision `json:"decision,omitzero"`
	Request      api.Interaction     `json:"request,omitempty"`
	LegacyNotice string              `json:"notice,omitempty"` // persisted by the screen observer
}

// valid checks records read from disk, including causes from the screen observer.
func (r record) valid() bool {
	if r.Phase != quiet && r.Phase != armed && r.Phase != ready && r.Phase != baseline {
		return false
	}
	c := r.Cause
	if c != nil && c.Decision != (api.PendingDecision{}) && (c.Kind != "action" || !c.Decision.Valid()) {
		return false
	}
	if c == nil || c.Kind == "ready" && c.Request == "" && c.LegacyNotice == "" {
		return true
	}
	if c.Kind != "action" || c.Request == "" && c.LegacyNotice == "" {
		return false
	}
	switch c.Request {
	case "", api.InteractionQuestion, api.InteractionPermission, "confirmation", "setup", "input":
	default:
		return false
	}
	return c.LegacyNotice == "" || c.LegacyNotice == "error" || c.LegacyNotice == "interrupted"
}

// slotID names one session lifetime: the native notice identifier.
func slotID(ref fleetclient.Reference) string {
	data, _ := json.Marshal(ref.SessionRef()) // string fields always encode
	return base64.RawURLEncoding.EncodeToString(data)
}

func idle(status api.TerminalStatus) bool {
	return status.Activity == api.ActivityIdle && status.Interaction == api.InteractionNone
}

func (c cause) text() string {
	if c.Kind == "ready" {
		return "ready"
	}
	return c.Request.RequestText()
}

// observe retains uncertainty but replaces positive identity and complete
// causes. It reports whether this evidence is qualified to post or clear.
func observe(previous record, present bool, ref fleetclient.Reference, session fleetclient.Session, revision int64) (record, bool) {
	// Unknown supervision is a gap for this lifetime. Keep a proven episode
	// and its acknowledgements, without arming or posting from this sample.
	if session.ParentUnresolved {
		if present {
			return previous, false
		}
		return record{Key: ref, Phase: quiet}, false
	}
	if session.Parent != nil {
		return record{Key: ref, Phase: quiet, ParentRevision: session.Revision}, true
	}
	foreground := fleetclient.NotificationForeground(session)
	status := session.TerminalStatus
	// A session can leave the root and return between two inventory reads.
	// Only a replacement foreground within this same clear can end its baseline.
	sameRevision := present && previous.ParentRevision == session.Revision
	if session.Revision != "" && session.Revision != api.BaseParentRevision && (!sameRevision || previous.Phase == baseline) {
		replaced := sameRevision && previous.Foreground != nil && foreground != nil &&
			!attention.SameForeground(previous.Foreground, foreground)
		if !replaced {
			next := record{Key: ref, Foreground: foreground, Phase: baseline, ParentRevision: session.Revision}
			// A clean sample or a proven replacement ends the baseline. A
			// sampling gap alone cannot forget the old foreground.
			if status.Source == api.SourceTerminal && (foreground == nil || idle(status)) {
				next.Phase = quiet
			} else if foreground == nil && sameRevision {
				next.Foreground = previous.Foreground
			}
			return next, true
		}
	}
	identityKnown := foreground != nil || session.Connection != nil || status.Source == api.SourceTerminal
	same := present && previous.Key == ref && (!identityKnown || attention.SameForeground(previous.Foreground, foreground))
	next := record{Key: ref, Foreground: foreground, Phase: quiet, ParentRevision: session.Revision}
	if same {
		next = previous
		next.ParentRevision = session.Revision
	}
	if foreground != nil {
		next.Foreground = foreground
	}
	qualified := identityKnown && !same
	if foreground != nil && status.Source == api.SourceTerminal {
		busy, settled := status.Interaction.Request() || status.Activity == api.ActivityWorking, idle(status)
		if busy {
			next.Phase = armed
		} else if settled && next.Phase == armed {
			next.Phase = ready
			next.ReadyGeneration = revision
		}
		// Retire a known obsolete visible cause before choosing its successor.
		if next.Cause != nil {
			if next.Cause.Kind == "ready" && busy || next.Cause.Kind == "action" && status.Interaction == api.InteractionNone {
				next.Cause = nil
				qualified = true
			}
		}
		var successor *cause
		if status.Interaction.Request() {
			successor = &cause{Kind: "action", Request: status.Interaction, Decision: status.Decision}
			qualified = true
		} else if settled && next.Phase == ready {
			successor = &cause{Kind: "ready"}
			qualified = true
		} else if settled || next.Cause == nil && status.Interaction == api.InteractionNone {
			qualified = true
		}
		if successor != nil {
			if next.Cause == nil || *next.Cause != *successor {
				next.AttentionEpisode = revision
			}
			next.Cause = successor
		}
	}
	return next, qualified
}

// project renders one session's verdict from its record and latest evidence.
func project(rec record, s seen) attention.Session {
	row := attention.Session{Slot: s.slot, Ref: s.ref, Delivery: attention.Clear}
	terminal := s.qualified && rec.Foreground != nil && s.status.Source == api.SourceTerminal
	pending := terminal && rec.Phase == ready && idle(s.status) && rec.ReadyGeneration > rec.AckedReadyGeneration
	if pending {
		row.ReadyGeneration, row.Foreground = rec.ReadyGeneration, rec.Foreground
	}
	c := rec.Cause
	if c == nil || rec.AttentionEpisode == rec.HandledEpisode || c.Kind == "ready" && rec.ReadyGeneration <= rec.AckedReadyGeneration {
		return row
	}
	row.Decision = c.Decision
	row.Title, row.Body, row.Episode, row.Delivery = displaytext.SingleLine(s.name), c.text(), rec.AttentionEpisode, attention.Keep
	if terminal && (c.Kind == "ready" && pending || c.Kind == "action" && c.Request == s.status.Interaction) {
		row.Delivery = attention.Post
	}
	return row
}
