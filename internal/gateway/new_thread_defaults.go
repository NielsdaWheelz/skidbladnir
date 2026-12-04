package gateway

import (
	"errors"
	"net/http"
	"net/url"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/newthread"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func (g *Gateway) getNewThreadDefaults(w http.ResponseWriter, r *http.Request) {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, errorInvalidRequest)
		return
	}
	for k, v := range q {
		if len(v) != 1 || k != "cwd" && k != "profile" {
			writeError(w, errorInvalidRequest)
			return
		}
	}
	page, err := g.sessions.NewThreadDefaults(q.Get("cwd"), q.Get("profile"))
	if err != nil {
		writeError(w, apiError{api.Error{Code: "NewThreadDefaultsUnavailable", Message: err.Error()}, http.StatusConflict})
		return
	}
	writeJSON(w, http.StatusOK, page, nil)
}

func (g *Gateway) putNewThreadDefaults(w http.ResponseWriter, r *http.Request) {
	input, ok := decodeJSON[struct {
		CWD                      string                  `json:"cwd" required:"true"`
		Selection                *api.NewThreadSelection `json:"selection"`
		Permission               string                  `json:"permission"`
		PromptSuggestionsEnabled *bool                   `json:"promptSuggestionsEnabled"`
	}](w, r)
	if !ok {
		return
	}
	err := g.sessions.SetNewThreadDefaults(r.Context(), input.CWD, api.NewThreadPreferences{
		Selection: input.Selection, Permission: input.Permission, PromptSuggestionsEnabled: input.PromptSuggestionsEnabled,
	})
	if err != nil {
		writeError(w, apiError{api.Error{Code: "NewThreadDefaultsRejected", Message: err.Error()}, http.StatusConflict})
		return
	}
	writeJSON(w, http.StatusOK, struct{}{}, nil)
}

func (g *Gateway) claudeCompactionWindow(w http.ResponseWriter, r *http.Request) {
	var saved api.ClaudeCompactionWindow
	var err error
	if r.Method == http.MethodGet {
		q, parseErr := url.ParseQuery(r.URL.RawQuery)
		if parseErr != nil || len(q) != 2 || len(q["profile"]) != 1 || q.Get("profile") == "" || len(q["account"]) != 1 || !api.ValidSHA256(q.Get("account")) {
			writeError(w, errorInvalidRequest)
			return
		}
		saved, err = g.sessions.ClaudeCompactionWindow(q.Get("profile"), q.Get("account"))
	} else {
		edit, ok := decodeJSON[api.ClaudeCompactionEdit](w, r)
		if !ok {
			return
		}
		if edit.Profile == "" || !api.ValidSHA256(edit.Account) || edit.ExpectedRevision < 0 {
			writeError(w, errorInvalidRequest)
			return
		}
		saved, err = g.sessions.SetClaudeCompactionWindow(r.Context(), edit)
	}
	switch {
	case errors.Is(err, newthread.ErrCompactionWindowInvalid):
		writeError(w, apiError{api.Error{Code: "ClaudeCompactionWindowInvalid", Message: err.Error()}, http.StatusBadRequest})
	case errors.Is(err, newthread.ErrCompactionWindowStale):
		writeError(w, apiError{api.Error{Code: "ClaudeCompactionWindowStale", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, sessions.ErrClaudeCompactionProfileUnavailable):
		writeError(w, apiError{api.Error{Code: "ClaudeCompactionProfileUnavailable", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, sessions.ErrClaudeCompactionHomeUnavailable):
		writeError(w, apiError{api.Error{Code: "ClaudeCompactionHomeUnavailable", Message: err.Error()}, http.StatusConflict})
	case errors.Is(err, sessions.ErrClaudeCompactionAccount):
		writeError(w, apiError{api.Error{Code: "ClaudeCompactionAccountChanged", Message: err.Error()}, http.StatusConflict})
	case err != nil:
		failure := errorInternal
		if r.Method == http.MethodPut {
			failure.Dispatch = "unknown"
		}
		writeError(w, failure)
	default:
		writeJSON(w, http.StatusOK, saved, nil)
	}
}
