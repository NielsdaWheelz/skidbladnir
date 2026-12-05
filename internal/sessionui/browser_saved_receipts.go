package sessionui

import (
	"context"
	"encoding/json"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

// The existing local reminder journal also carries lifecycle receipt addresses.
// Its operation prefix selects the original lookup endpoint; the encoded
// intention distinguishes different wake times, order assignments and undo ids.
// These local descriptors are never sent to the conversation-action endpoint.
func rememberSavedVisibility(ctx context.Context, client *fleetclient.Client, a triageAction) (string, error) {
	s := a.change.Selection
	if s == nil {
		return a.id, nil
	}
	intent, err := json.Marshal(a.change)
	if err != nil {
		return "", err
	}
	request := api.AgentConversationAction{Profile: s.Profile, CWD: s.CWD, Conversation: api.AgentConversation{Provider: a.provider, Account: s.Account, Thread: a.thread}, Operation: "visibility." + a.change.Operation, Confirm: a.change.Confirm, Revision: string(intent)}
	change, err := client.RememberConversationChange(ctx, a.machine, request, a.thread)
	return change.ID, err
}

func finishSavedVisibility(ctx context.Context, client *fleetclient.Client, a triageAction, r api.AppLifecycleReceipt, err error) error {
	if err == nil && a.change.Selection != nil && r.Thread == a.thread && r.ID == a.id && (r.State == "applied" || r.State == "refused") {
		return client.DismissConversationChange(ctx, a.machine, a.id)
	}
	return err
}
