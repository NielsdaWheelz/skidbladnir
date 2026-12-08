package fleetclient

import (
	"slices"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestCloseReceiptRequiresEvidenceBeforeRemovingTargets(t *testing.T) {
	root := api.LiveTarget{
		Address: api.LiveAddress{Host: "mh-" + strings.Repeat("1", 32), Enrollment: "d-" + strings.Repeat("2", 32), Instance: api.InstanceID(api.NewUUID())},
		Binding: api.ManagedBinding{Conversation: api.NewUUID(), Account: api.BoundSubscriber(strings.Repeat("3", 64)), Epoch: api.NewUUID()},
	}
	key := api.OperationKey{Incarnation: api.StoreIncarnation(api.NewUUID()), ID: api.NewUUID()}
	leaf := CloseSelection{Target: root, Key: key}
	proof := &api.CloseEffect{Phase: api.EffectClosed, ExitProof: "owned-exit", Writer: "provider_released"}
	closed := api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseClosed, Effect: proof}
	checked, err := leaf.CheckReceipt(closed)
	if err != nil || !checked.Complete() || !slices.Equal(checked.Ended(), []api.LiveTarget{root}) {
		t.Fatalf("valid leaf: %v, %v", checked.Ended(), err)
	}

	child := root
	child.Address.Instance = api.InstanceID(api.NewUUID())
	binding := child.Binding.(api.ManagedBinding)
	binding.Conversation, binding.Epoch = api.NewUUID(), api.NewUUID()
	child.Binding = binding
	plan := &api.ClosePlan{ID: api.NewUUID(), Members: []api.CloseMember{
		{Target: root, Mode: "managed", Incarnation: key.Incarnation, Children: []api.LiveTarget{child}},
		{Target: child, Mode: "managed", Incarnation: api.StoreIncarnation(api.NewUUID())},
	}}
	plan.Digest, _ = plan.ScopeDigest()
	family := CloseSelection{Target: root, Key: key, Plan: plan}
	a := api.CloseAttempt{Root: root.Address, ID: key.ID, Plan: api.OperationKey{Incarnation: key.Incarnation, ID: plan.ID}, Digest: plan.Digest}
	member := api.MemberReceipt{Participant: api.CloseParticipant{Attempt: a, Instance: child.Address.Instance, Incarnation: plan.Members[1].Incarnation},
		Phase: api.MemberClosed, Effect: proof}
	partial := api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseUnresolved, Attempt: &a, Members: []api.MemberReceipt{member}}
	checked, err = family.CheckReceipt(partial)
	if err != nil || checked.Complete() || !slices.Equal(checked.Ended(), []api.LiveTarget{child}) {
		t.Fatalf("partial family: %v, %v", checked.Ended(), err)
	}

	// A named singleton follows the same preview / confirm path as a family.
	// Only a proved pre-dispatch refusal lets a visit resume immediately.
	singleton := &api.ClosePlan{ID: api.NewUUID(), RunAs: api.CloseSelectedLogin, Members: []api.CloseMember{
		{Target: root, Incarnation: key.Incarnation, Mode: "managed"},
	}}
	singleton.Digest, _ = singleton.ScopeDigest()
	proposal := CloseSelection{Target: root, Key: api.OperationKey{Incarnation: key.Incarnation, ID: singleton.ID}}
	preview := api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseNeedsConfirmation, Plan: singleton}
	if receipt, err := proposal.CheckReceipt(preview); err != nil || receipt.Closed() || receipt.NotSent() {
		t.Fatalf("inert singleton preview: %v", err)
	}
	selected := CloseSelection{Target: root, Key: key, Plan: singleton}
	attempt := api.CloseAttempt{Root: root.Address, ID: key.ID, Plan: proposal.Key, Digest: singleton.Digest}
	refusal := api.MemberReceipt{Participant: api.CloseParticipant{Attempt: attempt, Instance: root.Address.Instance, Incarnation: key.Incarnation},
		Phase: api.MemberRefused, Effect: &api.CloseEffect{Phase: api.EffectRefused, Reason: "unsupported_provider"}}
	result := api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseUnresolved, Attempt: &attempt, Members: []api.MemberReceipt{refusal}}
	checked, err = selected.CheckReceipt(result)
	if reason, ok := checked.Refusal(root); err != nil || !ok || reason != "unsupported_provider" || !checked.NotSent() || checked.Closed() {
		t.Fatalf("singleton refusal: %v, %v", reason, err)
	}
	result.Members[0].Effect.Interrupt = "written"
	if checked, err = selected.CheckReceipt(result); err == nil || checked.NotSent() {
		t.Fatal("a written interrupt cannot prove a refusal before dispatch")
	}
	singleton.Members[0].Name = "different question"
	if _, err = proposal.CheckReceipt(preview); err == nil {
		t.Fatal("changed scope passed under the original digest")
	}

	for name, test := range map[string]struct {
		selection CloseSelection
		raw       api.LifecycleCloseResult
	}{
		"closed without proof": {leaf, api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseClosed}},
		"managed terminal proof alone": {leaf, api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseClosed,
			Effect: &api.CloseEffect{Phase: api.EffectClosed, Terminal: "closed", ExitProof: "terminal-exit"}}},
		"confirmation without plan": {leaf, api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseNeedsConfirmation}},
		"refused after interrupt": {leaf, api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseRefused,
			Effect: &api.CloseEffect{Phase: api.EffectRefused, Interrupt: "written"}}},
		"closed family missing root": {family, api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseClosed, Attempt: &a, Members: []api.MemberReceipt{member}}},
		"duplicate member":           {family, api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseUnresolved, Attempt: &a, Members: []api.MemberReceipt{member, member}}},
		"refused with closed child":  {family, api.LifecycleCloseResult{Root: root.Address, Phase: api.CloseRefused, Attempt: &a, Members: []api.MemberReceipt{member}}},
	} {
		t.Run(name, func(t *testing.T) {
			r, err := test.selection.CheckReceipt(test.raw)
			if err == nil || r.Complete() || len(r.Ended()) != 0 {
				t.Fatalf("contradictory receipt yielded authority: %v, %v", r.Ended(), err)
			}
		})
	}
	closed.Historical = true
	checked, err = leaf.CheckReceipt(closed)
	if err != nil || checked.Complete() || len(checked.Ended()) != 0 {
		t.Fatalf("historical receipt yielded authority: %v, %v", checked.Ended(), err)
	}
}
