package gateway

import (
	"errors"
	"net/http"
	"os"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (g *Gateway) observeHandoff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !api.ValidUUID(id) {
		writeError(w, errorInvalidRequest)
		return
	}
	out, err := g.sessions.ObserveSwitch(id)
	if errors.Is(err, os.ErrNotExist) {
		writeError(w, apiError{api.Error{Code: "AgentSwitchNotFound", Message: "no provider switch with that id is recorded here."}, http.StatusNotFound})
		return
	}
	if err != nil {
		writeError(w, apiError{api.Error{Code: "AgentSwitchUnavailable", Message: err.Error()}, http.StatusConflict})
		return
	}
	writeJSON(w, http.StatusOK, out, nil)
}

func (g *Gateway) orchestrationHistory(w http.ResponseWriter, r *http.Request) {
	q, ok := decodeJSON[api.OrchestrationReadRequest](w, r)
	if !ok {
		return
	}
	if !q.Valid() {
		writeError(w, errorInvalidRequest)
		return
	}
	caps, owner := g.lifecycle.Capabilities(), g.lifecycleOwner(r)
	if owner == "" || caps.Host != q.Conversation.Host || caps.Enrollment != q.Conversation.Enrollment {
		writeJSON(w, http.StatusOK, api.GapPage("saved_authority_changed", ""), nil)
		return
	}
	page := g.sessions.OrchestrationHistory(r.Context(), q, owner)
	writeJSON(w, http.StatusOK, page, nil)
	return
}

func (g *Gateway) appHistory(w http.ResponseWriter, r *http.Request) {
	q, ok := decodeJSON[api.AppHistoryRequest](w, r)
	if !ok {
		return
	}
	selection := q.LinkedFile
	if !api.ValidUUID(q.Thread) || (q.Item != "" && !api.ValidUUID(q.Item)) || len(q.After) > 4096 ||
		selection != nil && (q.After != "" || q.Item == "" || !selection.Valid()) {
		writeError(w, errorInvalidRequest)
		return
	}
	out, err := g.sessions.AppHistory(r.Context(), q)
	if err != nil {
		writeError(w, apiError{api.Error{Code: "AppHistoryUnavailable", Message: "saved app history is unavailable for that conversation or reading position."}, http.StatusConflict})
		return
	}
	if selection != nil {
		if out.Thread.ThreadID != q.Thread || out.Thread.EnvironmentID != g.machine.String() || len(out.Messages) != 1 {
			writeError(w, errorLinkedUnavailable)
			return
		}
		row := out.Messages[0]
		if row.ID != q.Item || row.Role != "assistant" || row.NativeThreadID == "" || row.NativeTurnID == "" || row.NativeItemID == "" {
			writeError(w, errorLinkedUnavailable)
			return
		}
		scope := []string{"saved", q.Thread, q.Item, row.Provider, row.Account, row.NativeThreadID, row.NativeTurnID, row.NativeItemID}
		g.readLinkedFile(w, r.Context(), scope, row.LinkedFiles, *selection, nil)
		return
	}
	byAccount := make(map[string]messageQuestions)
	rows := out.Messages[:0]
	for _, row := range out.Messages {
		hideLinkDestinations(row.LinkedFiles)
		if row.Provider == "codex" && (row.MessageQuestion != nil || row.Role == "user" && q.Item == "") {
			states, found := byAccount[row.Account]
			if !found {
				target := api.ReviewTarget{Session: api.SessionRef{Machine: g.machine.String()}, Thread: q.Thread, Account: row.Account, Foreground: api.PeerForeground{Provider: "Codex"}}
				states, err = g.questionStates(r.Context(), target, nil)
				if err != nil {
					reviewError(w, err)
					return
				}
				byAccount[row.Account] = states
			}
			states.project(row.MessageQuestion)
			if q.Item == "" && row.Role == "user" && states.folded(row.NativeTurnID, row.NativeItemID, row.ActionID) {
				continue
			}
		}
		rows = append(rows, row)
	}
	out.Messages = rows
	writeJSON(w, http.StatusOK, out, nil)
}
