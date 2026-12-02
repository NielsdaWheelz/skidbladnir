package fleetclient

import (
	"context"
	"net/http"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
)

func (client *Client) ReviewWorkspace(ctx context.Context, in api.ReviewWorkspaceRequest) (api.ReviewWorkspace, error) {
	var out api.ReviewWorkspace
	in.SessionProtocol = api.ManagedSessionProtocol
	err := client.Review(ctx, in.Target.Session.Machine, http.MethodPost, api.ReviewWorkspacePath, in, &out)
	return out, err
}

type workspaceReferenceResult struct {
	api.ReviewWorkspace
	Conversation api.ReviewConversation `json:"conversation"`
	Epoch        string                 `json:"epoch"`
	Editor       draftEditorStamp       `json:"editor"`
}

func (client *Client) workspaceReference(ctx context.Context, ref Reference, request Request) Result {
	var in struct {
		Conversation *api.ReviewConversation `json:"conversation,omitempty"`
		Epoch        string                  `json:"epoch,omitempty"`
		Directory    string                  `json:"directory,omitempty"`
		Path         string                  `json:"path,omitempty"`
	}
	if strictjson.Decode([]byte(request.Text), &in) != nil || (in.Directory == "") == (in.Path == "") ||
		(in.Conversation == nil) != (in.Epoch == "") || in.Path != "" && in.Conversation == nil ||
		in.Conversation != nil && (!api.ValidUUID(in.Epoch) || !api.ValidSHA256(in.Conversation.Account) || in.Conversation.Thread == "" ||
			(in.Conversation.Provider != "Codex" && in.Conversation.Provider != "Claude")) {
		return Failed("invalid_input", "not_sent")
	}
	page, err := client.managedPage(ctx, ref, in.Conversation, in.Epoch)
	if err != nil {
		return reviewFailure(err)
	}
	if page.Editor == nil || !slices.Contains(page.Capabilities, api.ReviewWorkspaceCapability) {
		return Failed("ReviewNotFound", "not_sent")
	}
	target := *page.Target
	out, err := client.ReviewWorkspace(ctx, api.ReviewWorkspaceRequest{Target: target, Epoch: page.Epoch, Directory: in.Directory, Path: in.Path})
	if err != nil {
		return reviewFailure(err)
	}
	if out.Directory != in.Directory || (out.Insert != "") != (in.Path != "") ||
		(out.Entries == nil) != (in.Path != "") || in.Path != "" && out.Parent != "" {
		return Failed("protocol_error", "not_sent")
	}
	return success(workspaceReferenceResult{
		ReviewWorkspace: out,
		Conversation:    api.ReviewConversation{Provider: target.Foreground.Provider, Account: target.Account, Thread: target.Thread},
		Epoch:           page.Epoch,
		Editor:          editorStamp(page.Editor),
	})
}
