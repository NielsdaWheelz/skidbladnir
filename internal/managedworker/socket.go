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
	WantResult     bool   `json:"want_result,omitempty"`
	ActionID       string `json:"action_id,omitempty"`
	Thread         string `json:"thread,omitempty"`
	Mode           string `json:"mode,omitempty"`
	ObservedRoot   string `json:"observed_root,omitempty"`
	EditorRevision int64  `json:"editor_revision,omitempty"`
	Cursor         string `json:"cursor,omitempty"`
	Op             string `json:"op"`
	JobID          string `json:"job_id,omitempty"`
	Brief          string `json:"brief,omitempty"`
}

type Response struct {
	Thread         string   `json:"thread"`
	CurrentRoot    string   `json:"current_root"`
	ActualRoot     string   `json:"actual_root"`
	EditorRevision int64    `json:"editor_revision"`
	AvailableModes []string `json:"available_modes"`
	State          string   `json:"state"`
	Reason         string   `json:"reason"`
	Draft          bool     `json:"draft"`
	Interaction    string   `json:"interaction"`
}

// Call opens a fresh connection and bounds its response. Cancellation closes
// only this request, never the worker or its turn.
func Call(ctx context.Context, path string, request Request) (Response, error) {
	var result Response
	err := call(ctx, path, request, &result, 4096)
	return result, err
}

var ErrReviewThreadChanged = errors.New("review conversation changed")

type Page struct {
	Blocks         []api.ReviewBlock `json:"blocks"`
	Thread         string            `json:"thread"`
	NextCursor     string            `json:"next_cursor"`
	ClippedBefore  bool              `json:"clipped_before"`
	OmittedBefore  bool              `json:"omitted_before"`
	Model          *string           `json:"model"`
	Effort         *string           `json:"effort"`
	CWD            string            `json:"cwd"`
	SettingsDigest string            `json:"settings_digest"`
}

func ReviewPage(ctx context.Context, path, cursor, expectedThread string) (Page, error) {
	var result struct {
		Page
		State string `json:"state"`
	}
	if err := call(ctx, path, Request{Op: "review_page", Cursor: cursor, Thread: expectedThread}, &result, (1<<20)+1); err != nil {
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
