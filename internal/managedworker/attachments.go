package managedworker

import (
	"context"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// ReviewAttachmentTarget reports the scope of the worker that could load a
// sealed attachment. Old workers cannot advertise the attachment protocol.
var ErrAttachmentUnavailable = errors.New("attachment type unavailable for this managed operation")

func ReviewAttachmentTarget(ctx context.Context, socket, thread, epoch string) (map[string][]string, error) {
	version, err := ReviewCompositionTarget(ctx, socket, thread, epoch)
	if err != nil {
		return nil, err
	}
	if version.Attachments != api.ReviewAttachmentsCapability || len(version.Types) == 0 {
		return nil, ErrAttachmentUnavailable
	}
	return version.Types, nil
}

type ReviewComposition struct {
	Requests             string              `json:"requests"`
	EditorFileClear      bool                `json:"editor_file_clear"`
	LinkedFile           string              `json:"linked_file"`
	ComposerCodeQuotes   string              `json:"composer_code_quotes"`
	ComposerGoal         string              `json:"composer_goal"`
	ComposerPullRequests string              `json:"composer_pull_requests"`
	ComposerCompaction   string              `json:"composer_compaction"`
	FreshContext         string              `json:"fresh_context"`
	ExecutionBackend     string              `json:"execution_backend"`
	Protocol             string              `json:"session_protocol"`
	Attachments          string              `json:"review_attachments"`
	Types                map[string][]string `json:"attachment_types"`
	Thread               string              `json:"thread"`
	Epoch                string              `json:"epoch"`
	Workspace            string              `json:"workspace"`
	InputHistory         string              `json:"review_input_history"`
}

func (c ReviewComposition) ServesRequests(thread string) bool {
	return c.Protocol == api.ManagedSessionProtocol && c.ExecutionBackend == ExecutionBackend &&
		c.Requests == api.RequestsCapability && thread != "" && c.Thread == thread && api.ValidUUID(c.Epoch)
}

func ReviewCompositionTarget(ctx context.Context, socket, thread, epoch string) (ReviewComposition, error) {
	version, err := sessionHandshake(ctx, socket)
	if err != nil {
		return ReviewComposition{}, err
	}
	if version.Workspace == "" && version.Attachments != api.ReviewAttachmentsCapability && version.InputHistory != api.ReviewInputHistoryCapability {
		return ReviewComposition{}, ErrAttachmentUnavailable
	}
	if version.Thread != thread || version.Epoch != epoch || !api.ValidUUID(version.Epoch) {
		return ReviewComposition{}, ErrReviewThreadChanged
	}
	return version, nil
}
