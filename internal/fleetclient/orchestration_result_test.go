package fleetclient

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
)

func TestOrchestrationResultRejectsChangedBindingWithinSeal(t *testing.T) {
	answer := strings.Repeat("x", api.ReviewPageSize) + " answer\n"
	id, thread, epoch := api.NewUUID(), api.NewUUID(), api.NewUUID()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offset, item := 0, "original-item"
		if r.URL.Query().Get("offset") != "0" {
			offset, item = api.ReviewPageSize, "another-item"
		}
		end := min(offset+api.ReviewPageSize, len(answer))
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.ReviewAsidePage{
			ActionID: id, State: api.ReviewResultAnswered, ActualRoot: "turn",
			Length: len(answer), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(answer))),
			Binding: &api.ReviewResultBinding{
				Thread: thread, Epoch: epoch, Digest: strings.Repeat("a", 64), AcceptedItem: item,
			},
			Offset: offset, Page: base64.StdEncoding.EncodeToString([]byte(answer[offset:end])),
		})
	}))
	defer srv.Close()
	client := Client{http: srv.Client()}
	_, err := client.ReadManagedResult(t.Context(), fleet.Target{Origin: srv.URL}, id)
	if err == nil {
		t.Fatal("accepted two pages from different native input bindings")
	}
}
