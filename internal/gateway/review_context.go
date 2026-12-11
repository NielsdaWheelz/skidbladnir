package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/review"
)

var errContextEndpoint = errors.New("finished context endpoint unavailable")
var errContextGap = errors.New("the selected history has a gap")

func (g *Gateway) contextHost(host, enrollment string, store api.StoreIncarnation) bool {
	if g.lifecycle == nil {
		return false
	}
	return g.lifecycle.Identity() == (api.HostIdentity{Protocol: api.LifecycleProtocol, Host: host,
		Enrollment: enrollment, StoreIncarnation: store})
}

func (g *Gateway) contextHome(setup api.ReviewAsideSetup) bool {
	a := setup.Placement
	return a.Parent.Valid() && lifecycleSessionRef(a.Parent) == setup.Supervisor &&
		g.contextHost(a.Parent.Address.Host, a.Parent.Address.Enrollment, a.ParentIncarnation)
}

func (g *Gateway) reviewContext(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("a")
	switch r.Method {
	case http.MethodGet:
		offset, valid := pageOffset(r.URL.RawQuery)
		if !valid {
			reviewError(w, review.ErrInvalid)
			return
		}
		page, err := g.reviews.ContextPage(action, offset)
		reviewResult(w, page, err)
	case http.MethodDelete:
		req, ok := decodeJSON[api.ReviewContextCancel](w, r)
		if !ok || !requireManagedReviewProtocol(w, req.SessionProtocol) {
			return
		}
		if err := g.reviews.CancelContext("", action); err != nil {
			reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodPut:
		req, ok := decodeJSON[api.ReviewContextPrepare](w, r)
		if !ok || !requireManagedReviewProtocol(w, req.SessionProtocol) {
			return
		}
		if !g.contextHome(req.Destination) {
			reviewError(w, review.ErrStale)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		var history func(io.Writer) (api.ReviewContextBounds, error)
		if req.Range != nil {
			history = func(out io.Writer) (api.ReviewContextBounds, error) {
				return g.writeReviewHistory(ctx, out, *req.Range)
			}
		}
		manifest, err := g.reviews.PrepareContext(ctx, action, req, history)
		switch {
		case errors.Is(err, errContextEndpoint):
			writeError(w, apiError{api.Error{Code: "ReviewContextGone", Message: "the finished reply is unavailable. choose another endpoint."}, http.StatusGone})
		case errors.Is(err, errContextGap):
			writeError(w, apiError{api.Error{Code: "ReviewContextGap", Message: "part of that history is missing. choose a shorter complete range."}, http.StatusConflict})
		default:
			reviewResult(w, manifest, err)
		}
	}
}

func (g *Gateway) reviewAsideInput(w http.ResponseWriter, r *http.Request) {
	aside, action := r.PathValue("s"), r.PathValue("a")
	if r.Method == http.MethodDelete {
		req, ok := decodeJSON[api.ReviewContextCancel](w, r)
		if !ok || !requireManagedReviewProtocol(w, req.SessionProtocol) {
			return
		}
		if err := g.reviews.CancelContext(aside, action); err != nil {
			reviewError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	offset, ok := pageOffset(r.URL.RawQuery)
	if !ok {
		reviewError(w, review.ErrInvalid)
		return
	}
	page, ok := decodeJSON[api.ReviewContextStage](w, r)
	if !ok || !requireManagedReviewProtocol(w, page.SessionProtocol) {
		return
	}
	placement := page.Manifest.Destination.Placement
	if placement.Launch.ID != aside || !g.contextHost(placement.DestinationHost, placement.DestinationEnrollment, placement.Launch.Incarnation) {
		reviewError(w, review.ErrStale)
		return
	}
	progress, err := g.reviews.StageContext(aside, action, offset, page)
	if errors.Is(err, review.ErrContextChecksum) {
		writeError(w, apiError{api.Error{Code: "ReviewContextRestart", Message: "context checksum failed. resume to restart transfer from the beginning."}, http.StatusConflict})
		return
	}
	reviewResult(w, progress, err)
}

func (g *Gateway) writeReviewHistory(ctx context.Context, out io.Writer, r api.ReviewContextRange) (api.ReviewContextBounds, error) {
	t := r.Target
	socket, err := g.resolveManagedActor(ctx, t)
	if err != nil {
		return api.ReviewContextBounds{}, err
	}
	if err := managedworker.CheckPassageProtocol(ctx, socket); err != nil {
		return api.ReviewContextBounds{}, err
	}
	return writeHistoryRange(out, r, func(cursor string) (managedworker.Page, error) {
		readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return managedworker.ReviewPage(readCtx, socket, cursor, t.Thread)
	})
}

func writeHistoryRange(out io.Writer, r api.ReviewContextRange, read func(string) (managedworker.Page, error)) (bounds api.ReviewContextBounds, err error) {
	var cursor string
	var previous api.ReviewBlock
	started := r.Start == nil
	pending := make(map[api.ReviewSource]bool, len(r.Candidates))
	for _, target := range r.Candidates {
		pending[target] = true
	}
	type boundary struct{ nativeThread, turn, cutoff string }
	enclosing := make(map[boundary]bool)

	for {
		page, err := read(cursor)
		if err != nil {
			if errors.Is(err, managedworker.ErrReviewThreadChanged) {
				return bounds, review.ErrStale
			}
			return bounds, err
		}
		if page.OmittedBefore && started {
			return bounds, errContextGap
		}
		if cursor == "" {
			bounds.MissingBefore = page.ClippedBefore
		}
		for _, block := range page.Blocks {
			if block.Source.ExportOnly || !historicalText(block) {
				continue
			}
			block.Source.Account = r.Target.Account
			item := block.Source
			if bounds.Last.Item != "" && item != bounds.Last {
				return bounds, errContextGap
			}
			// A native row can be split across transport pages. Observe the candidate once,
			// then keep writing all windows of the actual endpoint.
			reply := item.IsReply()
			enclosure := boundary{item.NativeThread, item.Turn, item.Cutoff}
			resolved := false
			if pending[item] {
				delete(pending, item)
				resolved = reply
				if !reply {
					enclosing[enclosure] = true
				}
			}
			if reply && enclosing[enclosure] &&
				(item.Provider != "claude" || strings.HasPrefix(item.Item, item.Cutoff+"/")) {
				delete(enclosing, enclosure)
				resolved = true
			}
			if !started {
				if item != *r.Start {
					if resolved && len(pending) == 0 && len(enclosing) == 0 {
						return bounds, errContextEndpoint
					}
					continue
				}
				started = true
				bounds.MissingBefore = false
			}
			if item.Projection != api.ReviewProjectionVersion(item.Provider) {
				return bounds, errContextGap
			}
			if !block.Sealed || item.Cutoff == "" || item.Kind != "item" ||
				item.Thread != r.Target.Thread || item.Provider != r.Candidates[0].Provider {
				return bounds, errContextEndpoint
			}
			if block.StartByte != 0 && !block.Continues(previous) {
				return bounds, errContextGap
			}
			if bounds.First.Item == "" {
				bounds.First = item
			}
			if !block.Continues(previous) {
				if _, err := fmt.Fprintf(out, "\n> [%s]\n> ", item.ItemKind); err != nil {
					return bounds, err
				}
			}
			if _, err := io.WriteString(out, strings.ReplaceAll(block.VisibleText, "\n", "\n> ")); err != nil {
				return bounds, err
			}
			previous = block
			if resolved && len(pending) == 0 && len(enclosing) == 0 {
				bounds.Last = item
			}
			if bounds.Last.Item != "" && !block.MoreInItem {
				_, err := io.WriteString(out, "\n")
				return bounds, err
			}
		}
		if page.NextCursor == "" {
			if bounds.Last.Item != "" {
				return bounds, errContextGap
			}
			return bounds, errContextEndpoint
		}
		if page.NextCursor == cursor {
			return bounds, errContextGap
		}
		cursor = page.NextCursor
	}
}

func (g *Gateway) verifyAsideInput(action string, in api.ReviewInput, socket string) error {
	ref := in.SealedInput
	if ref == nil {
		return nil
	}
	if !review.ValidSealedInput(in) || ref.Manifest.ActionID != action ||
		socket != g.sessions.AgentLaunchSocket(ref.AsideID) {
		return review.ErrStale
	}
	child, err := g.reviews.AsideChild(ref.AsideID)
	if err != nil {
		return err
	}
	if child.State != "created" || child.Ready == nil || *child.Ready != in.Target || child.ReadyEpoch != in.Epoch ||
		child.EffectiveModel != ref.EffectiveModel || child.Destination == nil || *child.Destination != ref.Manifest.Destination {
		return review.ErrStale
	}
	return g.reviews.VerifyStagedContext(ref.AsideID, ref.Manifest)
}
