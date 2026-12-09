package install

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func TestManagedOrchestrationCutoverRecognizesRetainedPredecessor(t *testing.T) {
	root := t.TempDir()
	var i installer
	i.dirs.State = filepath.Join(root, "state")
	i.dirs.Data = filepath.Join(root, "data")
	i.dirs.Config = filepath.Join(root, "config")
	write := func(path, body string) {
		t.Helper()
		if err := privatefile.WriteFile(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	host := "mh-" + strings.Repeat("a", 32)
	device := "d-" + strings.Repeat("b", 32)
	write(filepath.Join(i.dirs.State, "fleet.json"), `{"machine":"`+host+`","fleet":{"deviceId":"`+device+`","state":{"members":[{"deviceId":"`+device+`","kind":"computer","machine":"`+host+`"}]}}}`)
	write(filepath.Join(i.dirs.Config, "machine-handle"), host)
	for _, test := range []struct {
		name, witness string
		want          cutoverGeneration
	}{
		{"predecessor", "verified-token", cutoverLegacy},
		{"current", "verified-token\n" + api.ManagedSessionProtocol, cutoverCurrent},
	} {
		t.Run(test.name, func(t *testing.T) {
			write(filepath.Join(i.dirs.State, retainedHost), test.witness)
			write(filepath.Join(i.dirs.Data, "releases", retainedHost), i.dirs.State+"\n"+test.witness)
			got, err := i.crossesManagedOrchestration(context.Background(), releaseManifest{})
			if err != nil || got != test.want {
				t.Fatalf("retained generation = %v, %v; want %v", got, err, test.want)
			}
		})
	}
}

func TestManagedOrchestrationCutoverRequiresRetiredPredecessorSeal(t *testing.T) {
	state := t.TempDir()
	id := api.NewUUID()
	ledger := filepath.Join(state, "passage-actions.json")
	seal := filepath.Join(managedworker.ResultDirectory(state), "review-"+id+".result")
	writeLedger := func(acknowledged bool) {
		t.Helper()
		retired := map[string]string{}
		if acknowledged {
			retired["aside-result/"+id] = strings.Repeat("a", 64)
		}
		data, err := json.Marshal(map[string]any{
			"Reviews": map[string]any{}, "Retired": retired,
			"Inputs": map[string]any{id: map[string]any{"WantResult": true, "Receipt": api.ReviewReceipt{ActionID: id, State: "accepted"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteFile(ledger, data); err != nil {
			t.Fatal(err)
		}
	}
	blocked := func() {
		t.Helper()
		if err := checkManagedOrchestrationCutover(state); err == nil || !strings.Contains(err.Error(), id) {
			t.Fatalf("the original seal did not hold the upgrade: %v", err)
		}
	}
	writeLedger(false)
	if err := privatefile.WriteFile(seal, []byte("predecessor answer")); err != nil {
		t.Fatal(err)
	}
	blocked()
	writeLedger(true)
	blocked()
	if err := privatefile.WriteFile(seal, nil); err != nil {
		t.Fatal(err)
	}
	if err := checkManagedOrchestrationCutover(state); err != nil {
		t.Fatal(err)
	}
}

func TestManagedOrchestrationCutoverQualifiesVersionThree(t *testing.T) {
	root := t.TempDir()
	var i installer
	i.dirs.State, i.dirs.Data, i.dirs.Config = filepath.Join(root, "state"), filepath.Join(root, "data"), filepath.Join(root, "config")
	host, device := "mh-"+strings.Repeat("a", 32), "d-"+strings.Repeat("b", 32)
	write := func(path, body string) {
		t.Helper()
		if err := privatefile.WriteFile(path, []byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(i.dirs.State, "fleet.json"), `{"machine":"`+host+`","fleet":{"deviceId":"`+device+`","state":{"members":[{"deviceId":"`+device+`","kind":"computer","machine":"`+host+`"}]}}}`)
	handle := filepath.Join(i.dirs.Config, "machine-handle")
	write(handle, host)
	worker := filepath.Join(i.dirs.Data, "current", "managed", "bin", "skid-managed-worker")
	if err := os.MkdirAll(filepath.Dir(worker), 0700); err != nil {
		t.Fatal(err)
	}
	setProtocol := func(protocol string) {
		t.Helper()
		if err := os.WriteFile(worker, []byte("#!/bin/sh\nprintf '%s\\n' '"+protocol+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	manifest := releaseManifest{Version: "v0.40.2"}
	setProtocol("managed-session/3")
	generation, err := i.crossesManagedOrchestration(context.Background(), manifest)
	if err != nil || generation != cutoverManagedThree || !generation.predecessor() || !generation.orchestration() {
		t.Fatalf("/3 not routed through legacy gates: %v %v", generation, err)
	}
	// A current /3 ledger's unacknowledged seal is held by both censuses.
	id := api.NewUUID()
	ledger, _ := json.Marshal(map[string]any{"Reviews": map[string]any{}, "Retired": map[string]string{}, "Inputs": map[string]any{id: map[string]any{"WantResult": true, "Mode": "queue", "Receipt": api.ReviewReceipt{ActionID: id, State: "queued"}}}})
	if err := privatefile.WriteFile(filepath.Join(i.dirs.State, "passage-actions.json"), ledger); err != nil {
		t.Fatal(err)
	}
	if err := checkManagedOrchestrationCutover(i.dirs.State); err == nil {
		t.Fatal("unsettled /3 input passed cutover guard")
	}
	if err := review.New(i.dirs.State, host, "").CheckManagedThreeAdmissions(); err == nil {
		t.Fatal("unsettled /3 input passed /3 guard")
	}
	// A changed or absent handle cannot authorize the legacy path.
	write(handle, "mh-"+strings.Repeat("c", 32))
	if _, err := i.crossesManagedOrchestration(context.Background(), manifest); err == nil {
		t.Fatal("mismatched /3 identity was accepted")
	}
	if err := os.Remove(handle); err != nil {
		t.Fatal(err)
	}
	if _, err := i.crossesManagedOrchestration(context.Background(), manifest); err == nil {
		t.Fatal("missing /3 installation handle was accepted")
	}
	// A newer lifecycle identity cannot authorize an old worker as a predecessor.
	write(handle, host)
	write(filepath.Join(i.dirs.State, "fleet.json"), `{"machine":{"id":"`+host+`","lifecycle_generation":"`+api.NewUUID()+`"},"fleet":{"deviceId":"`+device+`","state":{"members":[{"deviceId":"`+device+`","kind":"computer","machine":"`+host+`"}]}}}`)
	if _, err := i.crossesManagedOrchestration(context.Background(), manifest); err == nil {
		t.Fatal("/3 worker with a current identity was accepted")
	}
	setProtocol("managed-session/2")
	if _, err := i.crossesManagedOrchestration(context.Background(), manifest); err == nil {
		t.Fatal("unknown protocol was accepted")
	}
	setProtocol("managed-session/4")
	if generation, err := i.crossesManagedOrchestration(context.Background(), manifest); err != nil || generation != cutoverManagedFour || generation.predecessor() {
		t.Fatalf("/4 changed: %v %v", generation, err)
	}
}

func TestManagedThreeReceiptAndRetirementProof(t *testing.T) {
	state := t.TempDir()
	id, thread, epoch := api.NewUUID(), api.NewUUID(), api.NewUUID()
	host := "mh-" + strings.Repeat("a", 32)
	target := api.ReviewTarget{Session: api.SessionRef{Machine: host, ConversationID: thread}, Thread: thread,
		Profile: "work", Account: "account", Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}}
	receipt := api.ReviewReceipt{ActionID: id, Target: target, Digest: strings.Repeat("a", 64), Epoch: epoch, State: "applied", NativeID: "codex-rpc/124"}
	write := func(mode string, want bool, r api.ReviewReceipt, tomb string) {
		t.Helper()
		retired := map[string]string{}
		if tomb != "" {
			retired["aside-result/"+id] = tomb
		}
		body, err := json.Marshal(map[string]any{"Reviews": map[string]any{}, "Retired": retired,
			"Inputs": map[string]any{id: map[string]any{"WantResult": want, "Mode": mode, "Receipt": r}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteFile(filepath.Join(state, "passage-actions.json"), body); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantOK bool) {
		t.Helper()
		err := review.New(state, host, "").CheckManagedThreeAdmissions()
		if (err == nil) != wantOK {
			t.Fatalf("/3 census success = %t, want %t: %v", err == nil, wantOK, err)
		}
	}
	write("action", false, receipt, "")
	check(true) // A typed action's applied receipt has its native witness.
	receipt.Reason = "native stop applied; delegated child stop unconfirmed"
	write("action", false, receipt, "")
	check(false)
	receipt.State, receipt.Reason, receipt.NativeID = "conflict", "conversation writer could not be verified.", ""
	write("direct", false, receipt, "")
	check(true)
	receipt.State, receipt.Reason = "unknown", "acceptance unconfirmed"
	write("direct", false, receipt, "")
	check(false)
	receipt.State, receipt.Reason, receipt.ActualRoot, receipt.AcceptedItem = "accepted", "", "turn", "item"
	write("direct", true, receipt, "")
	check(false)
	tomb := strings.Repeat("b", 64)
	write("direct", true, receipt, tomb)
	seal := filepath.Join(managedworker.ResultDirectory(state), "review-"+id+".result")
	if err := privatefile.WriteFile(seal, []byte("unretired")); err != nil {
		t.Fatal(err)
	}
	check(false) // A tombstone alone cannot retire bytes left by an interrupted write.
	if err := privatefile.WriteFile(seal, nil); err != nil {
		t.Fatal(err)
	}
	check(true) // /3 deliberately retains this empty fence after ack.
	if err := review.New(state, host, "").CheckPredecessorAdmissions(); err == nil {
		t.Fatal("v0.37 unlink rule unexpectedly accepted an empty /3 fence")
	}
}

func TestManagedThreeRejectsContradictoryReservation(t *testing.T) {
	state := t.TempDir()
	id, thread, epoch := api.NewUUID(), api.NewUUID(), api.NewUUID()
	host := "mh-" + strings.Repeat("a", 32)
	target := api.ReviewTarget{Session: api.SessionRef{Machine: host, ConversationID: thread}, Thread: thread,
		Profile: "work", Account: "account", Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"}}
	input := api.ReviewInput{Target: target, Mode: "direct", Epoch: epoch}
	receipt := api.ReviewReceipt{ActionID: id, Target: target, Digest: strings.Repeat("a", 64), Epoch: epoch, State: "conflict"}
	delivery := api.ReviewDelivery{ID: id, Input: input, Digest: receipt.Digest, Receipt: &receipt}
	body, err := json.Marshal(map[string]any{"Inputs": map[string]any{}, "Retired": map[string]string{},
		"Reviews": map[string]any{"home": map[string]any{"Deliveries": []any{map[string]any{"Delivery": delivery}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteFile(filepath.Join(state, "passage-actions.json"), body); err != nil {
		t.Fatal(err)
	}
	if err := review.New(state, host, "").CheckManagedThreeAdmissions(); err == nil || !strings.Contains(err.Error(), "reserved input") {
		t.Fatalf("contradictory reservation was not held: %v", err)
	}
}

func TestCutoverHoldsUnresolvedNativeDelegation(t *testing.T) {
	state := t.TempDir()
	id := api.NewUUID()
	path := filepath.Join(state, "agent-delegations", id+".json")
	write := func(taskState string) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"id": id, "state": taskState, "assignment": map[string]any{}})
		if err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteFile(path, body); err != nil {
			t.Fatal(err)
		}
	}
	write("running")
	if err := checkManagedOrchestrationCutover(state); err == nil {
		t.Fatal("live native delegation escaped cutover")
	}
	write("delivered")
	if err := checkManagedOrchestrationCutover(state); err != nil {
		t.Fatalf("settled native delegation blocked: %v", err)
	}
	for _, taskState := range []string{"delivered", "stopped", "failed", "disposed"} {
		body, _ := json.Marshal(map[string]any{"id": id, "state": taskState, "assignment": map[string]any{}, "seal": map[string]any{"state": "answered"}})
		if err := privatefile.WriteFile(path, body); err != nil {
			t.Fatal(err)
		}
		if err := checkManagedOrchestrationCutover(state); err == nil {
			t.Fatalf("%s task retained an unacknowledged seal", taskState)
		}
	}
}

func TestCutoverGenerationCombinesBothFences(t *testing.T) {
	for _, tc := range []struct {
		initial, combined cutoverGeneration
		orchestration     bool
	}{
		{cutoverCurrent, cutoverLegacy, false},
		{cutoverLegacy, cutoverLegacy, false},
		{cutoverManagedThree, cutoverManagedThree, true},
		{cutoverManagedFour, cutoverManagedFourLegacy, true},
	} {
		got := tc.initial.withPredecessor()
		if got != tc.combined || !got.predecessor() || got.orchestration() != tc.orchestration {
			t.Fatalf("combined %v = %v", tc.initial, got)
		}
	}
}

func TestManagedThreeWorkerJournalQualification(t *testing.T) {
	state := t.TempDir()
	thread, id, epoch, interaction := api.NewUUID(), api.NewUUID(), api.NewUUID(), api.NewUUID()
	digest := strings.Repeat("a", 64)
	requestDigest := strings.Repeat("b", 64)
	key := "AAAAAAAAAAAAAAAAAAAAAA" // base64url of one 16-byte socket key
	path := filepath.Join(managedworker.ResultDirectory(state), "managed-"+key+".json")
	entry := map[string]any{"action_id": id, "thread": thread, "epoch": epoch, "digest": digest,
		"request_digest": requestDigest, "interaction_id": interaction, "native_id": "request-1", "state": "submitted"}
	writeJournal := func() {
		t.Helper()
		body, err := json.Marshal(map[string]any{"thread": thread, "editor": map[string]any{}, "entries": map[string]any{id: entry}})
		if err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteFile(path, body); err != nil {
			t.Fatal(err)
		}
	}
	check := func(wantOK bool) {
		t.Helper()
		_, err := checkPredecessorEditor(path, state, cutoverManagedThree, "")
		if (err == nil) != wantOK {
			t.Fatalf("journal success = %t, want %t: %v", err == nil, wantOK, err)
		}
	}
	writeJournal()
	check(true)
	if _, err := checkPredecessorEditor(path, state, cutoverLegacy, ""); err == nil {
		t.Fatal("old generation accepted /3 journal state")
	}
	entry["state"] = "recorded"
	writeJournal()
	check(false)
	entry["state"] = "submitted"
	entry["native_id"] = ""
	writeJournal()
	check(false)
	entry["native_id"] = "request-1"
	entry["question_file_count"] = 1
	writeJournal()
	check(false)
	delete(entry, "question_file_count")
	entry["state"] = "applied"
	entry["native_id"] = "codex-rpc/124"
	writeJournal()
	check(false) // A worker action alone does not prove the gateway claim.
	r := api.ReviewReceipt{ActionID: id, Target: api.ReviewTarget{Thread: thread}, Digest: digest, Epoch: epoch, State: "applied", NativeID: "codex-rpc/124"}
	writeLedger := func() {
		t.Helper()
		body, err := json.Marshal(map[string]any{"Reviews": map[string]any{}, "Retired": map[string]string{}, "Inputs": map[string]any{id: map[string]any{"Mode": "action", "Socket": filepath.Join(managedworker.SocketDirectory(state), key), "Receipt": r}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := privatefile.WriteFile(filepath.Join(state, "passage-actions.json"), body); err != nil {
			t.Fatal(err)
		}
	}
	writeLedger()
	check(false) // A private worker fingerprint is not a gateway request digest.
	r.Digest = requestDigest
	writeLedger()
	check(true)
	r.Reason = "native stop applied; delegated child stop unconfirmed"
	writeLedger()
	check(false)
}
