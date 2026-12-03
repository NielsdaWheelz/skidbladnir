package fleetclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"unicode/utf8"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (client *Client) ReviewPlanExport(ctx context.Context, ref Reference, conversation api.ReviewConversation, epoch string, detail api.ReviewItemDetail) (api.ReviewPlanExport, error) {
	var contents bytes.Buffer
	var first *api.ReviewPlanExportPage
	var empty api.ReviewPlanExport
	for {
		offset := contents.Len()
		request := api.ReviewPageRequest{
			Target: api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID},
			Kind:   "conversation", Conversation: &conversation, Epoch: epoch, Detail: &detail, PlanOffset: &offset,
		}
		var page api.ReviewPage
		if err := client.Review(ctx, ref.Machine, http.MethodPost, "/v1/review-pages", request, &page); err != nil {
			return empty, err
		}
		if page.Session != ref.SessionRef() || page.Conversation == nil || *page.Conversation != conversation ||
			page.Epoch != epoch || len(page.Blocks) != 1 {
			return empty, errors.New("selected plan changed")
		}
		block := page.Blocks[0]
		chunk := block.PlanExport
		if !block.IsProposedPlan() || *block.Detail != detail || chunk == nil || !chunk.Valid(offset) {
			return empty, errors.New("invalid selected plan page")
		}
		if first == nil {
			first = chunk
		} else if chunk.Filename != first.Filename || chunk.SHA256 != first.SHA256 || chunk.Length != first.Length {
			return empty, errors.New("selected plan changed")
		}
		contents.Write(chunk.Data)
		if contents.Len() == chunk.Length {
			digest := sha256.Sum256(contents.Bytes())
			if hex.EncodeToString(digest[:]) != chunk.SHA256 || !utf8.Valid(contents.Bytes()) {
				return empty, errors.New("selected plan bytes changed")
			}
			return api.ReviewPlanExport{Filename: chunk.Filename, Markdown: contents.String()}, nil
		}
	}
}
