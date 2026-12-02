package gateway

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

func (g *Gateway) reviewFeedback(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewFeedbackRequest](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	if in.IncludeLogs == nil || !api.ValidUUID(in.Epoch) || !api.ValidUUID(in.Target.Thread) ||
		!api.ValidSHA256(in.Target.Account) || len(in.Report) > api.ReviewFeedbackReportLimit || strings.ContainsRune(in.Report, 0) {
		reviewError(w, review.ErrInvalid)
		return
	}
	if in.Target.Foreground.Provider != "Codex" {
		writeFeedbackUnavailable(w)
		return
	}
	ctx := r.Context()
	check, stop := context.WithTimeout(ctx, 5*time.Second)
	socket, err := g.managedActor(check, in.Target)
	stop()
	if err != nil {
		reviewError(w, err)
		return
	}
	err = managedworker.StreamFeedback(ctx, socket, in, func(size int64, reader io.Reader) error {
		check, stop := context.WithTimeout(ctx, 5*time.Second)
		current, err := g.managedActor(check, in.Target)
		stop()
		if err != nil || current != socket {
			return review.ErrStale
		}
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		// After headers, a broken stream is a short body against the promised size.
		_, _ = io.CopyN(w, reader, size)
		return nil
	})
	if errors.Is(err, managedworker.ErrReviewThreadChanged) || errors.Is(err, review.ErrStale) {
		reviewError(w, review.ErrStale)
	} else if err != nil {
		writeFeedbackUnavailable(w)
	}
}

func writeFeedbackUnavailable(w http.ResponseWriter) {
	writeError(w, apiError{api.Error{Code: "FeedbackUnavailable", Message: managedworker.ErrFeedbackUnavailable.Error()}, http.StatusConflict})
}
