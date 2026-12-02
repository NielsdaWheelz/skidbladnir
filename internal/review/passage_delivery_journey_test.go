package review

import (
	"fmt"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestPassageBindingKeepsRepeatedWordsAndTypedNumbersDistinctAfterReopen(t *testing.T) {
	const (
		machine = "mh-11111111111111111111111111111111"
		account = "account"
		thread  = "thread"
		root    = "root"
		epoch   = "00000000-0000-4000-8000-000000000001"
	)
	server := tmux.ServerIdentity{Epoch: "v1-00000000000000000000000000000000", PID: "1", StartTime: "1"}
	ref := api.SessionRef{Machine: machine, TmuxID: "$0", IdentityToken: server.SessionToken("$0")}
	target := api.ReviewTarget{Session: ref, PaneID: "%1", Profile: "codex", Account: account, Thread: thread,
		Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}}
	dir := t.TempDir()
	store := New(dir, machine)
	typed := "left [1] 👩🏻‍💻"
	right := "right"
	source := api.ReviewSource{Kind: "item", Provider: "codex", Account: account, Thread: thread, Turn: root,
		Item: "answer", ItemKind: "agentMessage", Projection: 1, Cutoff: "last"}
	ids := []string{"00000000-0000-4000-8000-000000000002", "00000000-0000-4000-8000-000000000003"}
	for i, action := range ids {
		selected := api.ReviewCitation{ID: action, Text: "identical source", Route: ref, Parts: []api.ReviewAnchor{{
			Source: source, StartByte: i * 100, EndByte: i*100 + len("identical source"), PrefixDigest: strings.Repeat("f", 64),
		}}}
		req := api.ReviewDeliveryRequest{Session: &ref, Target: target, Scope: "note", Mode: "direct",
			Epoch: epoch, ObservedRoot: root, Segments: []api.ReviewSegment{{Text: &typed}, {Citation: &selected}, {Text: &right}}}
		delivery, err := store.Reserve(ref.Handle(), action, req)
		if err != nil {
			t.Fatal(err)
		}
		if len(delivery.Markers) != 1 || delivery.Markers[0] != len(typed)+1 ||
			delivery.Input.Payload != typed+"\n[1]\n> identical source\n"+right {
			t.Fatalf("marker or exact outbound bytes changed: %+v", delivery)
		}
		receipt, claimed, err := store.ClaimInput(action, delivery.Input)
		if err != nil || !claimed {
			t.Fatalf("claim %v, %v", claimed, err)
		}
		receipt.State, receipt.ActualRoot = "steered", root
		if _, err = store.FinishInput(receipt); err != nil {
			t.Fatal(err)
		}
		if err = store.Receipt(ref.Handle(), action, receipt); err != nil {
			t.Fatal(err)
		}
		receipt.AcceptedItem = fmt.Sprintf("user-%d", i)
		if _, err = store.FinishInput(receipt); err != nil {
			t.Fatal(err)
		}
		if err = store.Receipt(ref.Handle(), action, receipt); err != nil {
			t.Fatal(err)
		}
	}
	store = New(dir, machine)
	query := api.ReviewBindingQuery{Provider: "Codex", Account: account, Thread: thread,
		Items: []api.ReviewBindingItem{{Turn: root, Item: "user-1"}}}
	response, pending, err := store.Bindings(query)
	bound := response.Bindings
	if err != nil || len(bound) != 1 || len(pending) != 0 || len(bound[0].Markers) != 1 ||
		bound[0].ActionID != ids[1] || bound[0].Citations[0].Parts[0].StartByte != 100 {
		t.Fatalf("binding %+v, pending %+v, err %v", bound, pending, err)
	}
}

func TestPassageBindingConflictLeavesOtherItemsAndFiltersLiveReads(t *testing.T) {
	store := New(t.TempDir(), "mh-11111111111111111111111111111111")
	target := api.ReviewTarget{Session: api.SessionRef{Machine: store.machine},
		Foreground: api.PeerForeground{Provider: "Claude"}, Thread: "thread", Account: "account"}
	const pending = "00000000-0000-4000-8000-000000000008"
	err := store.update(func(d *document) error {
		c := &collection{}
		d.Reviews["home"] = c
		for _, row := range []struct{ action, item string }{
			{"one", "collision"}, {"two", "collision"}, {"three", "good"},
		} {
			receipt := &api.ReviewReceipt{ActionID: row.action, Target: target, State: "accepted", ActualRoot: "root", AcceptedItem: row.item}
			c.Deliveries = append(c.Deliveries, reservation{Delivery: api.ReviewDelivery{ID: row.action, Receipt: receipt, Citations: []api.ReviewCitation{{ID: row.action}}, Markers: []int{0}}})
		}
		d.Inputs[pending] = InputClaim{Home: "home", Socket: "/private/tmp/unrelated", Receipt: api.ReviewReceipt{ActionID: pending, Target: target, State: "accepted", ActualRoot: "elsewhere"}}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	query := api.ReviewBindingQuery{Provider: "claude", Account: target.Account, Thread: target.Thread,
		Items: []api.ReviewBindingItem{{Turn: "root", Item: "collision"}, {Turn: "root", Item: "good"}}}
	found, work, err := store.Bindings(query)
	if err != nil || len(found.Bindings) != 1 || found.Bindings[0].Item != "good" ||
		len(found.Conflicts) != 1 || found.Conflicts[0].Item != "collision" || len(work) != 1 || work[0].ObserveLive {
		t.Fatalf("unrelated binding outcome: %+v %+v %v", found, work, err)
	}
	query.Actions = []string{pending}
	_, work, err = store.Bindings(query)
	if err != nil || len(work) != 1 || !work[0].ObserveLive {
		t.Fatalf("explicit action was not admitted to observation: %+v %v", work, err)
	}
}
