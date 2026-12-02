package review

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestConfirmedContextSurvivesIdleExpiryAndCannotBeCancelled(t *testing.T) {
	const (
		machine = "mh-11111111111111111111111111111111"
		idle    = "00000000-0000-4000-8000-000000000001"
		frozen  = "00000000-0000-4000-8000-000000000002"
		later   = "00000000-0000-4000-8000-000000000003"
		aside   = "00000000-0000-4000-8000-000000000004"
	)
	dir := t.TempDir()
	store := New(dir, machine)
	server := tmux.ServerIdentity{Epoch: "v1-00000000000000000000000000000000", PID: "1", StartTime: "1"}
	parent := api.SessionRef{Machine: machine, TmuxID: "$0", IdentityToken: server.SessionToken("$0")}
	question := "why did this change?"
	request := api.ReviewContextPrepare{Source: parent, Question: []api.ReviewSegment{{Text: &question}},
		Destination: api.ReviewAsideSetup{Machine: machine, Profile: "work", Account: "account", Provider: "Codex", CWD: dir, Supervisor: parent}}
	prepare := func(action string) api.ReviewContextManifest {
		t.Helper()
		m, err := store.PrepareContext(t.Context(), action, request, nil)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	prepare(idle)
	manifest := prepare(frozen)
	before, err := store.ContextPage(frozen, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ReserveAside(parent.Handle(), aside, frozen, api.ReviewAsideTurnRequest{Context: &manifest, Mode: "direct"}); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-contextIdle - time.Hour)
	for _, action := range []string{idle, frozen} {
		if err := os.Chtimes(store.contextPath("prepared", "", action)+".json", then, then); err != nil {
			t.Fatal(err)
		}
	}
	store = New(dir, machine)
	prepare(later)
	if _, err := store.ContextPage(idle, 0); !errors.Is(err, ErrMissing) {
		t.Errorf("unconfirmed preview survived expiry: %v", err)
	}
	if after, err := store.ContextPage(frozen, 0); err != nil || after.Page != before.Page {
		t.Errorf("confirmed question lost its staged input source: %v", err)
	}
	if err := store.CancelContext("", frozen); !errors.Is(err, ErrStale) {
		t.Errorf("cancel discarded the source of a confirmed question: %v", err)
	}
}
