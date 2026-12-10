package notifier

import (
	"encoding/base64"
	"encoding/json"
	"strings"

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
	NativeOpenRef        string                `json:"-"` // only while this observer knows how the episode was captured
	Foreground           *attention.Foreground `json:"foreground,omitempty"`
	Scope                string                `json:"scope,omitempty"`
	ParentRevision       string                `json:"parentRevision,omitempty"`
	Phase                phase                 `json:"phase"`
	ReadyGeneration      int64                 `json:"readyGeneration"`
	AttentionEpisode     int64                 `json:"attentionEpisode"`
	Cause                *cause                `json:"cause,omitempty"`
	HandledEpisode       int64                 `json:"handledEpisode"`
	AckedReadyGeneration int64                 `json:"ackedReadyGeneration"`
}

type cause struct {
	Kind     string              `json:"kind"` // ready | action
	Decision api.RequestDecision `json:"decision,omitzero"`
	Request  api.Interaction     `json:"request,omitempty"`
	Notice   api.Notice          `json:"notice,omitempty"`
}

// valid checks records read from disk, including causes from the screen observer.
func (r record) valid() bool {
	if r.Scope != "" && !api.ValidUUID(r.Scope) {
		return false
	}
	if r.Phase != quiet && r.Phase != armed && r.Phase != ready && r.Phase != baseline {
		return false
	}
	c := r.Cause
	if c != nil && c.Decision != (api.RequestDecision{}) {
		if c.Kind != "action" || !c.Decision.Valid() || c.Decision.Thread != r.Key.ConversationID || r.Foreground == nil ||
			c.Notice != "" || c.Request != api.InteractionPermission && c.Request != api.InteractionQuestion {
			return false
		}
	}
	if c == nil || c.Kind == "ready" && c.Request == "" && c.Notice == "" {
		return true
	}
	if c.Kind != "action" || c.Request == "" && c.Notice == "" {
		return false
	}
	if c.Request != "" && !c.Request.Request() {
		return false
	}
	return c.Notice == "" || c.Notice == api.NoticeError || c.Notice == api.NoticeInterrupted
}

// slotID names one session lifetime: the native notice identifier.
func slotID(ref fleetclient.Reference) string {
	data, _ := json.Marshal(ref.SessionRef()) // string fields always encode
	return base64.RawURLEncoding.EncodeToString(data)
}

// nativeOpenRef uses the typed binding attached to the screen observation's
// session and selected pane. An unproven or ambiguous target gets no link.
func nativeOpenRef(session fleetclient.Session) string {
	if session.Ref.ConversationID != "" {
		return ""
	}
	var found api.LiveTarget
	for _, target := range session.LiveTargets {
		pane, ok := fleetclient.RawTerminalForLive(target)
		if !ok || pane.PaneID != session.Ref.PaneID || !session.HasTerminal(pane) {
			continue
		}
		if found.Binding != nil {
			return ""
		}
		found = target
	}
	encoded, _ := api.EncodeLifecycleReference(found)
	return encoded
}

func idle(status api.TerminalStatus) bool {
	return status.Activity == api.ActivityIdle && status.Interaction == api.InteractionNone && status.Notice == ""
}

func terminalSource(source api.StatusSource) bool {
	return source == api.SourceTerminal || source == api.SourceScreen || source == api.SourceCodexPane || source == api.SourceClaude
}

func (c cause) text() string {
	if c.Kind == "ready" {
		return "ready"
	}
	var parts []string
	if c.Request != "" {
		parts = append(parts, c.Request.RequestText())
	}
	if c.Notice != "" {
		parts = append(parts, c.Notice.Text())
	}
	return strings.Join(parts, " · ")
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
	clickTarget := nativeOpenRef(session)
	foreground := fleetclient.NotificationForeground(session)
	status, scope := session.TerminalStatus, session.StatusThread
	if live, ok := session.ManagedLiveTarget(); ok {
		scope = live.Binding.(api.ManagedBinding).Epoch
	}
	terminal := terminalSource(status.Source)
	// A session can leave the root and return between two inventory reads.
	// Only a replacement foreground within this same clear can end its baseline.
	sameRevision := present && previous.ParentRevision == session.Revision
	if session.Revision != "" && session.Revision != api.BaseParentRevision && (!sameRevision || previous.Phase == baseline) {
		replaced := sameRevision && previous.Foreground != nil && foreground != nil &&
			(!attention.SameForeground(previous.Foreground, foreground) || scope != "" && previous.Scope != scope)
		if !replaced {
			next := record{Key: ref, NativeOpenRef: clickTarget, Foreground: foreground, Scope: scope, Phase: baseline, ParentRevision: session.Revision}
			// A clean sample or a proven replacement ends the baseline. A
			// sampling gap alone cannot forget the old foreground.
			if terminal && (foreground == nil || idle(status)) {
				next.Phase = quiet
			} else if foreground == nil && sameRevision {
				next.Foreground, next.Scope = previous.Foreground, previous.Scope
			}
			return next, true
		}
	}
	identityKnown := foreground != nil || session.Connection != nil || terminal
	// A new binding or enrollment cannot inherit an earlier attention episode.
	sameTarget := clickTarget == "" || previous.NativeOpenRef == "" || clickTarget == previous.NativeOpenRef
	same := present && previous.Key == ref && sameTarget && (scope == "" || scope == previous.Scope) && (!identityKnown || attention.SameForeground(previous.Foreground, foreground))
	next := record{Key: ref, NativeOpenRef: clickTarget, Foreground: foreground, Scope: scope, Phase: quiet, ParentRevision: session.Revision}
	if same {
		next = previous
		next.ParentRevision = session.Revision
		if clickTarget == "" {
			next.NativeOpenRef = ""
		}
	}
	if foreground != nil {
		next.Foreground = foreground
	}
	qualified := identityKnown && !same
	managed := ref.ConversationID != ""
	// Managed status qualifies request notices, not the native ready alarm.
	if foreground != nil && terminal {
		busy := status.Interaction.Request() || status.Activity == api.ActivityWorking
		noAction := status.Notice == "" && (status.Interaction == api.InteractionNone || status.Interaction == api.InteractionMenu)
		settled := idle(status)
		if busy && !managed {
			next.Phase = armed
		} else if settled && !managed && next.Phase == armed {
			next.Phase = ready
			next.ReadyGeneration = revision
		}
		// Retire a known obsolete visible cause before choosing its successor.
		if next.Cause != nil {
			if next.Cause.Kind == "ready" && busy || next.Cause.Kind == "action" && noAction {
				next.Cause = nil
				qualified = true
			}
		}
		var successor *cause
		if next.Cause != nil && next.Cause.Request != "" && status.Interaction == api.InteractionUnknown && next.Cause.Notice == status.Notice {
			// A hidden request and an unchanged notice do not establish a new episode.
			return next, false
		}
		if status.Interaction.Request() || status.Notice != "" {
			successor = &cause{Kind: "action", Notice: status.Notice, Decision: status.Decision}
			if status.Interaction.Request() {
				successor.Request = status.Interaction
			}
			qualified = true
		} else if settled && !managed && next.Phase == ready {
			successor = &cause{Kind: "ready"}
			qualified = true
		} else if settled || next.Cause == nil && noAction {
			qualified = true
		}
		if successor != nil {
			if next.Cause == nil || *next.Cause != *successor {
				next.AttentionEpisode = revision
				next.NativeOpenRef = clickTarget
			}
			next.Cause = successor
		}
	}
	return next, qualified
}

// project renders one session's verdict from its record and latest evidence.
func project(rec record, s seen) attention.Session {
	row := attention.Session{Slot: s.slot, Ref: s.ref, Delivery: attention.Clear}
	terminal := s.qualified && rec.Foreground != nil && terminalSource(s.status.Source)
	pending := terminal && rec.Phase == ready && idle(s.status) && rec.ReadyGeneration > rec.AckedReadyGeneration
	if pending {
		row.ReadyGeneration, row.Foreground, row.OpenRef = rec.ReadyGeneration, rec.Foreground, rec.NativeOpenRef
	}
	c := rec.Cause
	if c == nil || rec.AttentionEpisode == rec.HandledEpisode || c.Kind == "ready" && rec.ReadyGeneration <= rec.AckedReadyGeneration {
		return row
	}
	row.Decision, row.OpenRef = c.Decision, rec.NativeOpenRef
	row.Title, row.Body, row.Episode, row.Delivery = displaytext.SingleLine(s.name), c.text(), rec.AttentionEpisode, attention.Keep
	if c.Decision != (api.RequestDecision{}) && rec.Foreground != nil {
		row.Title = c.Decision.Summary
		row.Body = strings.Join([]string{strings.ToLower(displaytext.SingleLine(rec.Foreground.Provider)),
			displaytext.SingleLine(s.name) + " on " + displaytext.SingleLine(s.host), c.Decision.Requester}, " · ")
	}
	currentAction := c.Kind == "action" && c.Notice == s.status.Notice && c.Decision == s.status.Decision &&
		(c.Request == s.status.Interaction || c.Request == "" && !s.status.Interaction.Request())
	if terminal && (c.Kind == "ready" && pending || currentAction) {
		row.Delivery = attention.Post
	}
	return row
}
