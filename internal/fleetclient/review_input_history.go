package fleetclient

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/strictjson"
	"github.com/clipperhouse/uax29/v2/graphemes"
)

func (client *Client) ReviewInputHistory(ctx context.Context, in api.ReviewInputHistoryQuery) (api.ReviewInputHistory, error) {
	in.SessionProtocol = api.ManagedSessionProtocol
	var out api.ReviewInputHistory
	err := client.Review(ctx, in.Target.Session.Machine, http.MethodPost, api.ReviewInputHistoryPath, in, &out)
	return out, err
}

type draftEditorStamp struct {
	ID            string `json:"id"`
	Revision      int64  `json:"revision"`
	Size          int    `json:"size"`
	Pending       string `json:"pending,omitempty"`
	UnknownAction string `json:"unknownAction,omitempty"`
}

func editorStamp(editor *api.ReviewEditor) draftEditorStamp {
	return draftEditorStamp{ID: editor.ID, Revision: editor.Revision, Size: historyDraftSize(editor.Segments),
		Pending: editor.Pending, UnknownAction: editor.UnknownAction}
}

type inputHistoryResult struct {
	api.ReviewInputHistory
	Conversation api.ReviewConversation `json:"conversation"`
	Epoch        string                 `json:"epoch"`
	Editor       draftEditorStamp       `json:"editor"`
}

func (client *Client) inputHistory(ctx context.Context, ref Reference, request Request) Result {
	if len(request.Text) > api.ReviewInputHistoryQueryLimit || strings.ContainsRune(request.Text, 0) || !utf8.ValidString(request.Text) {
		return Failed("invalid_input", "not_sent")
	}
	page, err := client.managedPage(ctx, ref, nil, "")
	if err != nil {
		return reviewFailure(err)
	}
	if page.Editor == nil || !slices.Contains(page.Capabilities, api.ReviewInputHistoryCapability) {
		return Failed("ReviewNotFound", "not_sent")
	}
	target := *page.Target
	out, err := client.ReviewInputHistory(ctx, api.ReviewInputHistoryQuery{Target: target, Epoch: page.Epoch, Query: request.Text, Scope: request.HistoryScope})
	if err != nil {
		return reviewFailure(err)
	}
	return success(inputHistoryResult{
		ReviewInputHistory: out,
		Conversation:       api.ReviewConversation{Provider: target.Foreground.Provider, Account: target.Account, Thread: target.Thread},
		Epoch:              page.Epoch,
		Editor:             editorStamp(page.Editor),
	})
}

func (client *Client) replaceDraft(ctx context.Context, ref Reference, request Request) Result {
	var in api.ReviewDraftReplacement
	if strictjson.Decode([]byte(request.Text), &in) != nil ||
		!api.ValidUUID(request.ID) || !api.ValidUUID(in.Epoch) || !api.ValidUUID(in.EditorID) ||
		in.ExpectedRevision < 1 || in.End < 0 || !api.ValidSHA256(in.Conversation.Account) || in.Conversation.Thread == "" ||
		len(in.Text) == 0 || len(in.Text) > api.ReviewTextLimit ||
		review.ValidateSegments([]api.ReviewSegment{{Text: &in.Text}}) != nil {
		return Failed("invalid_input", "not_sent")
	}
	start := 0
	if in.Start != nil {
		start = *in.Start
		if start < 0 || start > in.End {
			return Failed("invalid_input", "not_sent")
		}
	}
	page, err := client.managedPage(ctx, ref, &in.Conversation, in.Epoch)
	if err != nil {
		return reviewFailure(err)
	}
	if page.Editor == nil || page.Editor.ID != in.EditorID {
		return Failed("ReviewStale", "not_sent")
	}
	if page.Editor.Revision == in.ExpectedRevision {
		size := historyDraftSize(page.Editor.Segments)
		if in.End > size || in.Start == nil && in.End != size {
			return Failed("invalid_input", "not_sent")
		}
		if page.Editor.Pending != "" || page.Editor.UnknownAction != "" {
			return success(api.ReviewEditorResult{State: "pending", Editor: *page.Editor})
		}
	}
	out, err := client.EditManaged(ctx, request.ID, api.ReviewEditorEdit{
		SessionProtocol: api.ManagedSessionProtocol, RequireIdle: true, Target: *page.Target, Epoch: in.Epoch, Editor: in.EditorID,
		ExpectedRevision: in.ExpectedRevision, Start: start, End: in.End, Caret: start + countClusters(in.Text),
		Segments: []api.ReviewSegment{{Text: &in.Text}},
	})
	if err != nil {
		return reviewFailure(err)
	}
	return success(out)
}

func historyDraftSize(parts []api.ReviewSegment) int {
	n := 0
	for _, part := range parts {
		if part.Text == nil {
			n++
		} else {
			n += countClusters(*part.Text)
		}
	}
	return n
}

func countClusters(text string) int {
	n := 0
	for it := graphemes.FromString(text); it.Next(); {
		n++
	}
	return n
}
