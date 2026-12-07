package gateway

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/workdir"
)

func (g *Gateway) reviewWorkspace(w http.ResponseWriter, r *http.Request) {
	in, ok := decodeJSON[api.ReviewWorkspaceRequest](w, r)
	if !ok || !requireManagedReviewProtocol(w, in.SessionProtocol) {
		return
	}
	if !api.ValidUUID(in.Epoch) || (in.Directory == "") == (in.Path == "") {
		reviewError(w, review.ErrInvalid)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	socket, err := g.managedActor(ctx, in.Target)
	if err != nil {
		reviewError(w, err)
		return
	}
	binding, err := managedworker.ReviewCompositionTarget(ctx, socket, in.Target.Thread, in.Epoch)
	if err != nil || binding.Workspace == "" {
		reviewError(w, review.ErrStale)
		return
	}
	out, err := workdir.ReviewWorkspace(ctx, binding.Workspace, in.Target.Foreground.Provider, in.Directory, in.Path)
	if err != nil {
		switch {
		case errors.Is(err, workdir.Invalid):
			reviewError(w, review.ErrInvalid)
		case errors.Is(err, workdir.TooLarge):
			reviewError(w, review.ErrOversize)
		case errors.Is(err, workdir.Unavailable):
			reviewError(w, review.ErrMissing)
		default:
			reviewError(w, err)
		}
		return
	}
	current, err := g.managedActor(ctx, in.Target)
	if err != nil || current != socket {
		reviewError(w, review.ErrStale)
		return
	}
	closing, err := managedworker.ReviewCompositionTarget(ctx, socket, in.Target.Thread, in.Epoch)
	if err != nil || closing.Workspace != binding.Workspace {
		reviewError(w, review.ErrStale)
		return
	}
	reviewResult(w, out, nil)
}
