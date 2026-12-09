package gateway

import (
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"

	"github.com/NielsdaWheelz/skidbladnir/internal/review"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) appLifecycle(w http.ResponseWriter, r *http.Request) {
	thread, id := r.PathValue("thread"), r.PathValue("id")
	if !api.ValidUUID(thread) || (id != "" && !api.ValidUUID(id)) {
		writeError(w, errorInvalidRequest)
		return
	}
	var out any
	var err error
	if id == "" {
		out, err = g.sessions.ReadAppLifecycle(r.Context(), thread)
	} else {
		var change *api.AppLifecycleChange
		if r.Method == http.MethodPut {
			in, ok := decodeJSON[api.AppLifecycleChange](w, r)
			if !ok {
				return
			}
			if !in.Valid() {
				writeError(w, errorInvalidRequest)
				return
			}
			change = &in
		}
		deleting := change != nil && change.Operation == "delete"
		if deleting {
			if !api.ValidUUID(id) || !api.ValidUUID(thread) {
				reviewError(w, review.ErrInvalid)
				return
			}
			g.delegationMu.Lock()
			defer g.delegationMu.Unlock()
			if err := g.prepareTaskDeletion(thread, id); err != nil {
				reviewError(w, err)
				return
			}
		}
		active, release, e := g.archiveTasks(change != nil && change.Operation == "archive")

		if e != nil {
			release()
			writeError(w, errorInternal)
			return
		}
		receipt, actionErr := g.sessions.AppLifecycleAction(r.Context(), thread, id, change, active)
		release()
		out, err = receipt, actionErr
		if deleting && (errors.Is(err, sessions.ErrAppLifecycleWriterLive) || errors.Is(err, sessions.ErrConversationActionInvalid) || errors.Is(err, sessions.ErrConversationActionConflict)) {
			if e := privatefile.Remove(g.taskDeleteIntent(thread, id)); e != nil {
				err = errors.Join(err, e)
			}
		}
		if err == nil && (deleting || receipt.State == "applied" && receipt.Lifecycle != nil && receipt.Lifecycle.State == "deleted") {
			if !deleting {
				g.delegationMu.Lock()
			}
			err = g.recordTaskDeletion(receipt)
			if !deleting {
				g.delegationMu.Unlock()
			}
			if err != nil {
				err = errors.Join(sessions.ErrAppLifecycleUnknown, err)
			}
		}
		if err == nil && receipt.State == "applied" && receipt.Lifecycle != nil && receipt.Lifecycle.State == "deleted" {
			threads := []string{thread}
			for _, side := range receipt.SideChats {
				threads = append(threads, side.Thread)
			}
			if err = g.schedules.RemoveThreads(threads); err != nil {
				err = errors.Join(sessions.ErrAppLifecycleUnknown, err)
			}
		}
	}
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, out, nil)
	case errors.Is(err, os.ErrNotExist):
		writeError(w, apiError{api.Error{Code: "LifecycleNotFound", Message: "no lifecycle action with that id is recorded here."}, http.StatusNotFound})
	case errors.Is(err, sessions.ErrConversationDeleted):
		writeError(w, apiError{api.Error{Code: "ConversationDeleted", Message: err.Error()}, http.StatusGone})
	case errors.Is(err, sessions.ErrAppLifecycleWriterLive):
		writeError(w, apiError{api.Error{Code: "LifecycleWriterLive", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, sessions.ErrAppLifecycleUnknown):
		w.(*trackedResponseWriter).dispatch = "unknown"
		writeError(w, apiError{api.Error{Code: "LifecycleUnknown", Message: "the writer has not confirmed the change. check its saved action."}, http.StatusBadGateway})
	case errors.Is(err, sessions.ErrConversationActionConflict):
		writeError(w, apiError{api.Error{Code: "LifecycleConflict", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, sessions.ErrConversationActionInvalid):
		writeError(w, errorInvalidRequest)
	default:
		writeError(w, apiError{api.Error{Code: "LifecycleUnavailable", Message: "the saved conversation or its writer could not be verified."}, http.StatusConflict})
	}
}
