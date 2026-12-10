package api

import (
	"strings"
	"testing"
	"time"
)

func TestStatusEvidence(t *testing.T) {
	observed := TerminalStatus{Activity: ActivityIdle, Interaction: InteractionNone, Source: SourceTerminal, Reason: ReasonRecognized}
	for _, test := range []struct {
		open     string
		status   TerminalStatus
		agent    bool
		evidence string
	}{
		{"direct", observed, true, "inferred from terminal"},
		{"terminal", UnknownStatus(ReasonLayoutUnknown), true, "inferred from terminal"},
		{"managed", observed, true, "worker status"},
		{"terminal", UnknownStatus(ReasonProviderUnrecognized), false, ""},
		{"terminal", UnknownStatus(ReasonNativeUnobserved), true, "native agy"},
	} {
		view := PresentStatus(test.status, test.agent, SessionOpen{Kind: test.open}, time.Time{})
		if view.Evidence != test.evidence {
			t.Errorf("%s/%s: evidence %q, want %q", test.open, test.status.Reason, view.Evidence, test.evidence)
		}
	}
}

func TestScreenStatus(t *testing.T) {
	for _, test := range []struct {
		activity          Activity
		interaction       Interaction
		notice            Notice
		reason            StatusReason
		sign              StatusSign
		label             string
		legacyInteraction Interaction
	}{
		{ActivityUnknown, InteractionPermission, "", ReasonPartial, SignRequest, "needs permission", InteractionUnknown},
		{ActivityUnknown, InteractionMenu, "", ReasonPartial, SignTerminal, "menu open", InteractionUnknown},
		{ActivityStarting, InteractionNone, "", ReasonRecognized, SignWorking, "starting", InteractionUnknown},
		{ActivityWorking, InteractionUnknown, "", ReasonEvidenceClipped, SignWorking, "working", InteractionUnknown},
		{ActivityIdle, InteractionUnknown, "", ReasonPartial, SignUnknown, "idle", InteractionUnknown},
		{ActivityUnknown, InteractionNone, NoticeError, ReasonEvidenceConflict, SignError, "error shown", InteractionUnknown},
		{ActivityIdle, InteractionNone, NoticeInterrupted, ReasonRecognized, SignTerminal, "interruption shown", InteractionNone},
		{ActivityIdle, InteractionConfirmation, NoticeError, ReasonRecognized, SignRequest, "needs review", InteractionQuestion},
	} {
		s := TerminalStatus{Activity: test.activity, Interaction: test.interaction, Notice: test.notice, Reason: test.reason, Source: SourceScreen}
		view := PresentStatus(s, true, SessionOpen{Kind: "direct"}, time.Time{})
		if view.Sign != test.sign || view.Label != test.label || view.Evidence != "inferred from terminal" {
			t.Errorf("%+v: unexpected presentation %+v", s, view)
		}
		want := UnknownStatus(ReasonLayoutUnknown)
		if test.legacyInteraction != InteractionUnknown {
			want = TerminalStatus{Activity: s.Activity, Interaction: test.legacyInteraction, Source: SourceTerminal, Reason: ReasonRecognized}
		}
		if got := s.ForProtocol(""); got != want || !got.Valid() {
			t.Errorf("%+v: v0.38 status %+v, want %+v", s, got, want)
		}
		if got := s.ForProtocol(ScreenStatusProtocol); got != s {
			t.Errorf("negotiated screen lost facts: %+v", got)
		}
	}
}

func TestScreenFactsCannotAuthorizeManagedActions(t *testing.T) {
	s := TerminalStatus{Source: SourceScreen, Reason: ReasonPartial, Activity: ActivityUnknown, Interaction: InteractionPermission}
	s.Decision = RequestDecision{Account: strings.Repeat("a", 64), Thread: "thread", Handle: "12345678-1234-4123-8123-123456789abc", Summary: "run true", Requester: "main turn"}
	if !s.Decision.Valid() || s.Valid() {
		t.Fatal("screen admitted a decision")
	}
	s.Decision = RequestDecision{}
	s.Attention = AttentionForReason("connection_lost")
	if s.Valid() {
		t.Fatal("screen admitted worker attention")
	}
	managed := TerminalStatus{Source: SourceTerminal, Reason: ReasonRecognized, Activity: ActivityIdle, Interaction: InteractionSetup}
	if managed.Valid() {
		t.Fatal("managed status admitted a screen-only request type")
	}
	managed.Interaction, managed.Notice = InteractionNone, NoticeError
	if managed.Valid() {
		t.Fatal("managed status admitted a screen notice")
	}
}
