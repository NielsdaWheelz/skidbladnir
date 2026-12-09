package lifecycle

import (
	"errors"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestFrozenFirstInputSurvivesLostReply(t *testing.T) {
	ctx := t.Context()
	host, enrollment := "mh-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "d-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	store, err := Create(ctx, t.TempDir(), host, enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.SetGate(ctx, false); err != nil {
		t.Fatal(err)
	}
	launch := LaunchService{Store: store}
	key := api.OperationKey{Incarnation: store.Incarnation(), ID: api.NewUUID()}
	command := api.AgentCreate{Options: api.AgentLaunchRequest{Interface: api.LaunchManaged, LaunchProtocol: api.AgentLaunchProtocol, SessionProtocol: api.ManagedSessionProtocol, CWD: "~", ManagedBrief: "/feedback details"}}
	req, err := api.EncodeCreateCommand(command)
	if err != nil {
		t.Fatal(err)
	}
	selection, err := selectCreate(command)
	if err != nil {
		t.Fatal(err)
	}
	record, err := launch.reserve(ctx, enrollment, key, req, selection)
	if err != nil {
		t.Fatal(err)
	}
	command.Options.ManagedBrief = "changed"
	other, err := api.EncodeCreateCommand(command)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = launch.reserve(ctx, enrollment, key, other, selection); !errors.Is(err, ErrLaunchConflict) {
		t.Fatalf("changed brief reused original launch: %v", err)
	}
	// The transport crossed the public birth boundary. Record the same opened
	// receipt the runtime produces, then exercise the real claim transactions.
	conversation := api.AgentConversation{Provider: "codex", Account: "personal", Thread: api.NewUUID()}
	birth := api.LifecycleLaunchReceipt{Operation: key, Phase: api.LaunchOpened, Target: &api.LiveTarget{
		Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: record.instance},
		Binding: api.ManagedBinding{Conversation: conversation.Thread, Account: api.BoundSubscriber("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), Epoch: api.NewUUID()},
	}}
	setLaunchConversation(&birth, conversation, true)
	wire, err := api.EncodeJSON(birth)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.db.ExecContext(ctx, "UPDATE operation SET phase='opened',receipt=? WHERE id=?", wire, key.ID); err != nil {
		t.Fatal(err)
	}
	subject := birth.FirstInput.Subject
	if _, err := launch.FirstInput(ctx, subject, "someone-else"); !errors.Is(err, ErrLaunchOwner) {
		t.Fatalf("read under another owner: %v", err)
	}
	claimed, brief, _, err := launch.ClaimFirstInput(ctx, enrollment, key)
	if err != nil || brief != "/feedback details" || claimed.FirstInput.Admission.Kind() != "uncertain" {
		t.Fatalf("claim %q %v", brief, err)
	}
	_, again, _, err := launch.ClaimFirstInput(ctx, enrollment, key)
	if err != nil || again != "" {
		t.Fatalf("replayed an uncertain claim: %q %v", again, err)
	}
	input := api.OrchestrationReceipt{Subject: subject, Admission: api.RefusedAdmission("FeedbackConsentRequired")}
	if _, err = launch.FinishFirstInput(ctx, enrollment, key, input); err != nil {
		t.Fatal(err)
	}
	for _, observe := range []bool{false, true} {
		if observe {
			seen, err := launch.Get(ctx, enrollment, key)
			if err != nil || seen.Saved == nil || seen.FirstInput.Admission.Reason() != "FeedbackConsentRequired" {
				t.Fatalf("lost partial receipt %v", err)
			}
		} else {
			seen, err := launch.FirstInput(ctx, subject, enrollment)
			if err != nil || seen.Reason() != "FeedbackConsentRequired" {
				t.Fatalf("lost first-input outcome %v", err)
			}
		}
	}
}
