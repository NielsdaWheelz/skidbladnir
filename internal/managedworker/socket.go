// Package managedworker speaks the private, one-request worker socket protocol.
package managedworker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

type Request struct {
	Home           string                 `json:"home,omitempty"`
	Scope          string                 `json:"scope,omitempty"`
	Epoch          string                 `json:"epoch,omitempty"`
	EditID         string                 `json:"edit_id,omitempty"`
	Edit           *EditorEdit            `json:"edit,omitempty"`
	InteractionID  string                 `json:"interaction_id,omitempty"`
	Answer         *string                `json:"answer,omitempty"`
	Latest         bool                   `json:"latest,omitempty"`
	Account        string                 `json:"account,omitempty"`
	Seek           *api.ReviewSeek        `json:"seek,omitempty"`
	Since          string                 `json:"since,omitempty"`
	SealedInput    *api.ReviewSealedInput `json:"sealed_input,omitempty"`
	WantResult     bool                   `json:"want_result,omitempty"`
	ActionID       string                 `json:"action_id,omitempty"`
	Thread         string                 `json:"thread,omitempty"`
	Mode           string                 `json:"mode,omitempty"`
	ObservedRoot   string                 `json:"observed_root,omitempty"`
	EditorRevision int64                  `json:"editor_revision,omitempty"`
	Cursor         string                 `json:"cursor,omitempty"`
	Op             string                 `json:"op"`
	JobID          string                 `json:"job_id,omitempty"`
	Brief          string                 `json:"brief,omitempty"`
}

type Response struct {
	Models             []string               `json:"models"`
	ModelConfirmed     bool                   `json:"model_confirmed"`
	Epoch              string                 `json:"epoch"`
	Editor             *api.ReviewEditor      `json:"editor"`
	PendingInteraction *api.ReviewInteraction `json:"pending_interaction"`
	Mode               string                 `json:"mode"`
	ObservedRoot       string                 `json:"observed_root"`
	AcceptedItem       string                 `json:"accepted_item"`
	Caret              int                    `json:"caret"`
	AppliedRevision    int64                  `json:"applied_revision"`
	Model              string                 `json:"model"`
	RequestedModel     string                 `json:"requested_model"`
	Thread             string                 `json:"thread"`
	CurrentRoot        string                 `json:"current_root"`
	ActualRoot         string                 `json:"actual_root"`
	EditorRevision     int64                  `json:"editor_revision"`
	AvailableModes     []string               `json:"available_modes"`
	State              string                 `json:"state"`
	Reason             string                 `json:"reason"`
	Draft              bool                   `json:"draft"`
	Interaction        string                 `json:"interaction"`
}

// Call opens a fresh connection and bounds its response. Cancellation closes
// only this request, never the worker or its turn.
func Call(ctx context.Context, path string, request Request) (Response, error) {
	var result Response
	limit := int64(4096)
	switch request.Op {
	case "managed-editor", "managed-pending", "review-controls":
		limit = api.ReviewResponseLimit
	}
	err := call(ctx, path, request, &result, limit)
	return result, err
}

type EditorEdit struct {
	Editor           string              `json:"editor"`
	ExpectedRevision int64               `json:"expectedRevision"`
	Start            int                 `json:"start"`
	End              int                 `json:"end"`
	Caret            int                 `json:"caret"`
	Segments         []api.ReviewSegment `json:"segments"`
}

var ErrReviewThreadChanged = errors.New("review conversation changed")
var ErrReviewViewIncompatible = errors.New("worker must be updated for the managed conversation view")
var ErrReviewViewOffline = errors.New("managed conversation is offline")
var ErrReviewViewInvalid = errors.New("invalid managed conversation position")
var ErrReviewPositionUnavailable = errors.New("original position unavailable")
var ErrReviewWindowExpired = errors.New("reading position expired · reopen the conversation")
var ErrReviewSeekBusy = errors.New("source busy · try again")

type View struct {
	Blocks         []api.ReviewBlock      `json:"blocks"`
	Thread         string                 `json:"thread"`
	OlderCursor    string                 `json:"older_cursor"`
	NewerCursor    string                 `json:"newer_cursor"`
	Epoch          string                 `json:"epoch"`
	Revision       string                 `json:"revision"`
	Reset          bool                   `json:"reset"`
	Unchanged      bool                   `json:"unchanged"`
	CurrentRoot    string                 `json:"current_root"`
	Model          string                 `json:"model"`
	Activity       string                 `json:"activity"`
	Modes          []string               `json:"available_modes"`
	EditorRevision int64                  `json:"editor_revision"`
	Editor         *api.ReviewEditor      `json:"editor"`
	Interaction    *api.ReviewInteraction `json:"pending_interaction"`
	SeekState      string                 `json:"seek_state"`
	Continuation   string                 `json:"continuation"`
	Citation       *api.ReviewCitation    `json:"citation"`
	OmittedBefore  bool                   `json:"omitted_before"`
}

func ReadView(ctx context.Context, path, account string, request api.ReviewPageRequest) (View, error) {
	var result struct {
		View
		State string `json:"state"`
	}
	thread := ""
	if request.Conversation != nil {
		thread = request.Conversation.Thread
	}
	input := Request{Op: "review_page", Account: account, Thread: thread, Latest: request.Latest, Cursor: request.Cursor, Seek: request.Seek, Since: request.Since}
	if err := call(ctx, path, input, &result, (1<<20)+1); err != nil {
		if errors.Is(err, io.EOF) && errors.Is(CheckPassageProtocol(ctx, path), ErrPassageProtocol) {
			return View{}, ErrPassageProtocol
		}
		return View{}, err
	}
	switch result.State {
	case "changed":
		return View{}, ErrReviewThreadChanged
	case "oversize":
		return View{}, io.ErrShortBuffer
	case "unavailable":
		return View{}, ErrReviewViewOffline
	case "invalid":
		return View{}, ErrReviewViewInvalid
	case "expired":
		return View{}, ErrReviewWindowExpired
	case "busy":
		return View{}, ErrReviewSeekBusy
	case "page":
		if result.Blocks == nil || result.Thread == "" || result.Epoch == "" {
			return View{}, ErrReviewViewIncompatible
		}
		if thread != "" && result.Thread != thread {
			return View{}, ErrReviewThreadChanged
		}
		if result.SeekState == "unavailable" {
			return View{}, ErrReviewPositionUnavailable
		}
		return result.View, nil
	default:
		return View{}, ErrReviewViewIncompatible
	}
}

type Page struct {
	Blocks        []api.ReviewBlock `json:"blocks"`
	Thread        string            `json:"thread"`
	NextCursor    string            `json:"next_cursor"`
	ClippedBefore bool              `json:"clipped_before"`
	OmittedBefore bool              `json:"omitted_before"`
}

func ReviewPage(ctx context.Context, path, cursor, expectedThread string) (Page, error) {
	var result struct {
		Page
		State string `json:"state"`
	}
	if err := call(ctx, path, Request{Op: "review_history", Cursor: cursor, Thread: expectedThread}, &result, (1<<20)+1); err != nil {
		return Page{}, err
	}
	switch result.State {
	case "changed":
		return Page{}, ErrReviewThreadChanged
	case "oversize":
		return Page{}, io.ErrShortBuffer
	}
	if result.Blocks == nil || result.Thread == "" {
		return Page{}, errors.New("worker could not read conversation page")
	}
	return result.Page, nil
}

func call(ctx context.Context, path string, request Request, result any, limit int64) error {
	dialer := net.Dialer{Timeout: time.Second}
	connection, err := dialer.DialContext(ctx, "unix", path)
	if err != nil {
		return err
	}
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()
	// Marshal once, checking the encoded bound before the worker receives any bytes.
	encoded, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if len(encoded)+1 > 6*api.JobPageSize+1024 {
		return io.ErrShortBuffer
	}
	encoded = append(encoded, '\n')
	if _, err := connection.Write(encoded); err != nil {
		return err
	}
	return json.NewDecoder(io.LimitReader(connection, limit)).Decode(result)
}
