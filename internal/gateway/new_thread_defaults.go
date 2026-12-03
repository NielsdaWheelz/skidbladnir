package gateway

import (
	"net/http"
	"net/url"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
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
