package fleetclient

import (
	"context"
	"io"
	"mime"
	"net/http"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ExportTranscript copies the gateway's visible transcript to the caller's
// writer. On a transport or writer error the caller must discard partial bytes.
// A successful source-level omission is labelled in the text itself.
func (client *Client) ExportTranscript(ctx context.Context, ref Reference, conversation *api.ReviewConversation, workID string, lastResponse bool, dst io.Writer) (bool, *Failure) {
	return client.ExportTranscriptAtEpoch(ctx, ref, conversation, workID, "", lastResponse, dst)
}

// ExportTranscriptAtEpoch requires the first review page to match an observed epoch.
func (client *Client) ExportTranscriptAtEpoch(ctx context.Context, ref Reference, conversation *api.ReviewConversation, workID, epoch string, lastResponse bool, dst io.Writer) (bool, *Failure) {
	if !ref.valid() || epoch != "" && !api.ValidUUID(epoch) || workID != "" && (conversation == nil || !api.ValidReviewWorkID(workID)) {
		return false, Failed("invalid_input", "not_sent").Error
	}
	target, ok := client.peerByMachine(ref.Machine)
	if !ok {
		return false, Failed("machine_unknown", "not_sent").Error
	}
	in := api.ReviewTranscriptRequest{
		Target:       api.Target{TmuxID: ref.TmuxID, IdentityToken: ref.IdentityToken, PaneID: ref.PaneID},
		Conversation: conversation, WorkID: workID, Epoch: epoch,
	}
	if lastResponse {
		in.Mode = api.ReviewTranscriptLastResponse
	}
	body, err := api.EncodeJSON(in)
	if err != nil || len(body) > MaximumInputBytes {
		return false, Failed("invalid_input", "not_sent").Error
	}
	route := wireRoute{method: http.MethodPost, path: api.ReviewTranscriptPath}
	response, failure := client.openResponse(ctx, target, "review_held", route, body, "text/plain, application/json")
	if failure != nil {
		return false, failure
	}
	defer response.Body.Close()
	mediaType, params, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil {
		return false, Failed("protocol_error", "not_sent").Error
	}
	if response.StatusCode != http.StatusOK && mediaType == "application/json" {
		encoded, err := io.ReadAll(io.LimitReader(response.Body, MaximumControlBytes+1))
		if err == nil && len(encoded) <= MaximumControlBytes {
			if failure := decodeFailure("review", encoded, "not_sent", ref.Machine); failure != nil {
				return false, failure
			}
		}
	}
	partial := response.Header.Get(api.ReviewTranscriptPartial)
	if response.StatusCode != http.StatusOK || mediaType != "text/plain" || params["charset"] != "utf-8" ||
		partial != "true" && partial != "false" || response.ContentLength < 0 {
		return false, Failed("protocol_error", "not_sent").Error
	}
	n, err := io.Copy(dst, response.Body)
	if err != nil || n != response.ContentLength {
		return false, &Failure{Code: "transcript_incomplete", Dispatch: "not_sent", Message: "transcript transfer interrupted"}
	}
	return partial == "true", nil
}
