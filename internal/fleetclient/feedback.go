package fleetclient

import (
	"archive/zip"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// SaveLocalFeedback accepts the previous report-only desktop entry until it
// uses the native consent form. Visible transcript consent cannot include logs.
func (client *Client) SaveLocalFeedback(ctx context.Context, request Request, path string, includeTranscript bool) (bool, *Failure) {
	if includeTranscript {
		return false, &Failure{Code: "feedback_consent_required", Dispatch: "not_sent", Message: "native provider logs require separate consent"}
	}
	return false, client.SaveNativeFeedback(ctx, request, path, false)
}

// SaveNativeFeedback publishes the provider's complete ZIP at a new local path.
func (client *Client) SaveNativeFeedback(ctx context.Context, request Request, path string, includeLogs bool) *Failure {
	return client.SaveFeedback(ctx, request, path, includeLogs).Error
}

type FeedbackReceipt struct {
	Conversation        api.ReviewConversation `json:"conversation"`
	Epoch               string                 `json:"epoch"`
	IncludeProviderLogs bool                   `json:"includeProviderLogs"`
}

// SaveFeedback reports the captured conversation after the archive is saved.
func (client *Client) SaveFeedback(ctx context.Context, request Request, path string, includeLogs bool) Result {
	if path == "" || (request.Conversation == nil) != (request.Epoch == "") ||
		len(request.Text) > api.ReviewFeedbackReportLimit || strings.ContainsRune(request.Text, 0) {
		return Failed("invalid_input", "not_sent")
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return feedbackFileFailure(err)
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~/"))
	}
	ref, failure := client.ResolveTerminal(ctx, request)
	if failure != nil {
		return Result{Error: failure}
	}
	read, cancel := context.WithTimeout(ctx, Timeout)
	view, err := client.managedView(read, ref, request.Conversation, request.Epoch)
	cancel()
	if err != nil {
		return reviewFailure(err)
	}
	actor := *view.Target
	if actor.Foreground.Provider == "Claude" {
		return Result{Error: &Failure{
			Code: "ClaudeFeedbackNativeOnly", Dispatch: "not_sent",
			Message: "local archive saving is unavailable for this managed claude session. the enrolled first-party profiles offer external submission after consent.",
		}}
	}

	if _, err := os.Lstat(path); err == nil {
		return feedbackFileFailure(os.ErrExist)
	} else if !errors.Is(err, os.ErrNotExist) {
		return feedbackFileFailure(err)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".skid-feedback-*")
	if err != nil {
		return feedbackFileFailure(err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	target, ok := client.peerByMachine(actor.Session.Machine)
	if !ok {
		return Failed("machine_unknown", "not_sent")
	}
	input := api.ReviewFeedbackRequest{
		SessionProtocol: api.ManagedSessionProtocol, Target: actor,
		Epoch: view.Epoch, Report: request.Text, IncludeLogs: &includeLogs,
	}
	body, err := api.EncodeJSON(input)
	if err != nil || len(body) > MaximumInputBytes {
		return Failed("invalid_input", "not_sent")
	}
	route := wireRoute{method: http.MethodPost, path: api.ReviewFeedbackPath, write: true}
	response, failure := client.openResponse(ctx, target, "review_held", route, body, "application/zip, application/json")
	if failure != nil {
		return Result{Error: failure}
	}
	defer response.Body.Close()
	mediaType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if response.StatusCode != http.StatusOK && mediaType == "application/json" {
		encoded, err := io.ReadAll(io.LimitReader(response.Body, MaximumControlBytes+1))
		if err == nil && len(encoded) <= MaximumControlBytes {
			if failure := decodeFailure("review", encoded, "not_sent", target.Machine); failure != nil {
				return Result{Error: failure}
			}
		}
	}
	size := response.ContentLength
	if response.StatusCode != http.StatusOK || mediaType != "application/zip" || size <= 0 || size > api.ReviewFeedbackArchiveLimit {
		return Failed("protocol_error", "not_sent")
	}
	if _, err := io.CopyN(file, response.Body, size); err != nil {
		return Result{Error: &Failure{Code: "feedback_incomplete", Dispatch: "not_sent", Message: "feedback archive transfer interrupted"}}
	}
	if _, err := zip.NewReader(file, size); err != nil {
		return Result{Error: &Failure{Code: "feedback_incomplete", Dispatch: "not_sent", Message: "feedback archive is invalid"}}
	}
	if err := file.Close(); err != nil {
		return feedbackFileFailure(err)
	}
	if ctx.Err() != nil {
		return Failed("feedback_canceled", "not_sent")
	}
	if err := os.Link(file.Name(), path); err != nil {
		return feedbackFileFailure(err)
	}
	return success(FeedbackReceipt{
		Conversation: api.ReviewConversation{
			Provider: actor.Foreground.Provider, Account: actor.Account, Thread: actor.Thread,
		},
		Epoch: view.Epoch, IncludeProviderLogs: includeLogs,
	})
}

func feedbackFileFailure(err error) Result {
	if errors.Is(err, os.ErrExist) {
		return Result{Error: &Failure{Code: "feedback_destination_exists", Dispatch: "not_sent", Message: "destination file exists"}}
	}
	return Result{Error: &Failure{Code: "feedback_save_failed", Dispatch: "not_sent", Message: "could not save the local feedback archive"}}
}
