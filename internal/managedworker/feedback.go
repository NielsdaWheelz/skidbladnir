package managedworker

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var ErrFeedbackUnavailable = errors.New("native local feedback is unavailable for this session or consent choice")

// StreamFeedback reads one bounded JSON header followed by exactly the
// announced number of ZIP bytes on the same worker connection.
func StreamFeedback(ctx context.Context, socket string, in api.ReviewFeedbackRequest, stream func(int64, io.Reader) error) error {
	dialer := net.Dialer{Timeout: time.Second}
	connection, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return ErrFeedbackUnavailable
	}
	defer connection.Close()
	stop := context.AfterFunc(ctx, func() { _ = connection.Close() })
	defer stop()

	request := struct {
		Op              string `json:"op"`
		SessionProtocol string `json:"session_protocol"`
		Account         string `json:"account"`
		Thread          string `json:"thread"`
		Epoch           string `json:"epoch"`
		Report          string `json:"report"`
		IncludeLogs     bool   `json:"include_logs"`
	}{"feedback-save", in.SessionProtocol, in.Target.Account, in.Target.Thread, in.Epoch, in.Report, *in.IncludeLogs}
	if err := connection.SetDeadline(time.Now().Add(65 * time.Second)); err != nil {
		return ErrFeedbackUnavailable
	}
	if err := json.NewEncoder(connection).Encode(request); err != nil {
		return ErrFeedbackUnavailable
	}
	reader := bufio.NewReaderSize(connection, 1024)
	header, err := reader.ReadSlice('\n')
	if err != nil {
		return ErrFeedbackUnavailable
	}
	var out struct {
		State  string `json:"state"`
		Thread string `json:"thread"`
		Epoch  string `json:"epoch"`
		Size   int64  `json:"size"`
	}
	if err := json.Unmarshal(header, &out); err != nil {
		return ErrFeedbackUnavailable
	}
	if out.State == "changed" {
		return ErrReviewThreadChanged
	}
	if out.State != "archive" || out.Thread != in.Target.Thread || out.Epoch != in.Epoch ||
		out.Size <= 0 || out.Size > api.ReviewFeedbackArchiveLimit {
		return ErrFeedbackUnavailable
	}
	if err := connection.SetDeadline(time.Time{}); err != nil {
		return ErrFeedbackUnavailable
	}
	return stream(out.Size, io.LimitReader(reader, out.Size))
}
