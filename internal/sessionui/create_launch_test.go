package sessionui

import "testing"

// The desktop cannot approve a project layout, so its refusal must name the
// CLI command and point at the directory, not echo the worker's code.
func TestLayoutUnapprovedRefusal(t *testing.T) {
	m := &model{ctx: t.Context(), cursor: -1}
	m.fold = fold{kind: foldDraft}
	m.form.submission = agentFlight{draft: "d"}
	run := &desktopLaunch{draft: launchDraft{ID: "d", Choices: make([]launchChoiceRequest, 1)}, rows: make([]launchProgress, 1), running: []bool{true}, open: true}
	m.launches = []*desktopLaunch{run}
	m.updateDraftLaunch(launchUpdated{id: "d", row: launchProgress{State: "refused", Reason: layoutUnapprovedCode}})
	if m.form.focus != formDirectory || m.form.refusal != layoutUnapproved || run.open || m.form.submission != nil {
		t.Fatalf("focus %d, refusal %q, open %v, submission %v", m.form.focus, m.form.refusal, run.open, m.form.submission)
	}
	if got := worktreeRemovalReason(layoutUnapprovedCode); got != layoutUnapproved {
		t.Fatalf("worktree removal reason %q", got)
	}
}
