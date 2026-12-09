package api

import (
	"strings"
	"testing"
)

func TestNativeAssignmentSurvivesLifecycleSelection(t *testing.T) {
	a := &NativeAssignment{
		InputID: NewUUID(), Brief: "read the assignment", Grant: DelegationModes{Permission: "Supervised", Interaction: "default"},
		OwnConversationTaskControl: true, Files: []AssignmentFile{}, Billing: "included",
	}
	account := strings.Repeat("a", 64)
	r := AgentLaunchRequest{LaunchProtocol: AgentLaunchProtocol, Interface: LaunchNative, Profile: "research",
		CWD: "~", ExpectedAccount: account, EnrollmentScope: EnrollmentScope(strings.Repeat("b", 64)), Assignment: a}
	payload, err := EncodeCreateCommand(AgentCreate{Options: r})
	if err != nil {
		t.Fatal(err)
	}
	command, err := DecodeCreateCommand(payload)
	if err != nil {
		t.Fatal(err)
	}
	options := command.(AgentCreate).Options
	id := AssignmentLaunchID(a.InputID)
	if !options.ValidAssignment(id) {
		t.Fatal("the selected profile and pinned subscriber displaced the native assignment")
	}
	options.RunAs = UseSelectedLogin()
	if options.ValidAssignment(id) {
		t.Fatal("the assignment accepted a different subscriber selection")
	}
}
