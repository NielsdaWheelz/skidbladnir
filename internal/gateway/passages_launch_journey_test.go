package gateway

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPassagesCreateRejectsRetiredAndInvalidInterfaceBeforeWriting(t *testing.T) {
	gateway := New(Config{StateDir: t.TempDir()})
	for _, journey := range []struct{ title, json string }{
		{"retired managed flag", `{"kind":"agent","cwd":"~","profile":"work","managed":true}`},
		{"missing interface from retired client", `{"kind":"agent","cwd":"~","profile":"work"}`},
		{"invalid interface", `{"kind":"agent","cwd":"~","profile":"work","interface":"external"}`},
		{"explicit native on a terminal", `{"kind":"terminal","cwd":"~","interface":"native"}`},
	} {
		t.Run(journey.title, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/v1/sessions", strings.NewReader(journey.json))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set(api.PassageProtocolHeader, api.PassageProtocol)
			recorder := httptest.NewRecorder()
			// Withhold the session manager to make any attempted write fail this journey.
			gateway.routes.ServeHTTP(&trackedResponseWriter{ResponseWriter: recorder, dispatch: "not_sent"}, request)
			if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), `"dispatch":"not_sent"`) {
				t.Fatalf("got %d %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestPassagesWorkerInputRequiresScopedCredential(t *testing.T) {
	gateway := New(Config{StateDir: t.TempDir(), Logger: slog.New(slog.DiscardHandler)})
	request := httptest.NewRequest(http.MethodPost, "/v1/internal/managed-submit",
		strings.NewReader(`{"socket":"/tmp/wrong","actionId":"8da4244b-f598-47b8-9998-49bc264adfc3","mode":"direct","epoch":"b4c6676d-1775-438f-9c2a-d81adc647e3c","editorRevision":0}`))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "127.0.0.1:29999"
	recorder := httptest.NewRecorder()
	gateway.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), `"dispatch":"not_sent"`) {
		t.Fatalf("got %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestPassagesOfflinePhoneOutboxCannotReachRetainedWrites(t *testing.T) {
	gateway := New(Config{StateDir: t.TempDir()})
	const handle = "t-aabbccddeeff1122"
	const action = "8da4244b-f598-47b8-9998-49bc264adfc3"
	for _, path := range []string{
		"/v1/reviews/" + handle + "/deliveries/" + action,
		"/v1/reviews/" + handle + "/asides/" + action + "/turns/" + action,
		"/v1/review-input/" + action,
	} {
		request := httptest.NewRequest(http.MethodPut, path, strings.NewReader("{}"))
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		gateway.routes.ServeHTTP(&trackedResponseWriter{ResponseWriter: recorder, dispatch: "not_sent"}, request)
		if recorder.Code != http.StatusConflict || !strings.Contains(recorder.Body.String(), "PassageProtocolMismatch") {
			t.Fatalf("%s got %d %s", path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestPassagesHardCutAbandonsClaimedOldInputs(t *testing.T) {
	const action = "8da4244b-f598-47b8-9998-49bc264adfc3"
	state := t.TempDir()
	old := `{"Reviews":{},"Retired":{},"Inputs":{"` + action + `":{"Receipt":{"state":"claimed"}}}}`
	if err := os.WriteFile(filepath.Join(state, "reviews.json"), []byte(old), 0600); err != nil {
		t.Fatal(err)
	}
	gateway := New(Config{StateDir: state})
	request := httptest.NewRequest(http.MethodGet, "/v1/review-input/"+action, nil)
	request.Header.Set(api.PassageProtocolHeader, api.PassageProtocol)
	recorder := httptest.NewRecorder()
	gateway.routes.ServeHTTP(&trackedResponseWriter{ResponseWriter: recorder}, request)
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "ReviewNotFound") {
		t.Fatalf("old input remained in lookup: %d %s", recorder.Code, recorder.Body.String())
	}
	if _, err := os.Stat(filepath.Join(state, "passage-actions.json")); !os.IsNotExist(err) {
		t.Fatalf("read produced a new state file: %v", err)
	}
}
