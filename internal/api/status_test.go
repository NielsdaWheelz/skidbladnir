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
		activity    Activity
		interaction Interaction
		notice      Notice
		reason      StatusReason
		sign        StatusSign
		label       string
	}{
		{ActivityUnknown, InteractionPermission, "", ReasonPartial, SignRequest, "needs permission"},
		{ActivityUnknown, InteractionMenu, "", ReasonPartial, SignTerminal, "menu open"},
		{ActivityStarting, InteractionNone, "", ReasonRecognized, SignWorking, "starting"},
		{ActivityWorking, InteractionUnknown, "", ReasonEvidenceClipped, SignWorking, "working"},
		{ActivityIdle, InteractionUnknown, "", ReasonPartial, SignUnknown, "idle"},
		{ActivityUnknown, InteractionNone, NoticeError, ReasonEvidenceConflict, SignError, "error shown"},
		{ActivityIdle, InteractionNone, NoticeInterrupted, ReasonRecognized, SignTerminal, "interruption shown"},
		{ActivityIdle, InteractionConfirmation, NoticeError, ReasonRecognized, SignRequest, "needs review"},
	} {
		s := TerminalStatus{Activity: test.activity, Interaction: test.interaction, Notice: test.notice, Reason: test.reason, Source: SourceScreen}
		view := PresentStatus(s, true, SessionOpen{Kind: "direct"}, time.Time{})
		if view.Sign != test.sign || view.Label != test.label || view.Evidence != "inferred from terminal" {
			t.Errorf("%+v: unexpected presentation %+v", s, view)
		}
	}
}

func TestScreenFactsCannotAuthorizeManagedActions(t *testing.T) {
	s := TerminalStatus{Source: SourceScreen, Reason: ReasonPartial, Activity: ActivityUnknown, Interaction: InteractionPermission}
	s.Decision = PendingDecision{Account: strings.Repeat("a", 64), Thread: "thread", Epoch: "12345678-1234-4123-8123-123456789abc", ID: "request"}
	if !s.Decision.Valid() || s.Valid() {
		t.Fatal("screen admitted a decision")
	}
	s.Decision = PendingDecision{}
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
