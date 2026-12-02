package gateway

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
	"github.com/NielsdaWheelz/skidbladnir/internal/machine"
	"github.com/NielsdaWheelz/skidbladnir/internal/managedworker"
	"github.com/NielsdaWheelz/skidbladnir/internal/privatefile"
	"github.com/NielsdaWheelz/skidbladnir/internal/tmux"
)

func TestPassageChildCitationSurvivesAcrossHostsAndRestart(t *testing.T) {
	for _, prior := range []string{"unbound", "claimed", "unknown"} {
		t.Run(prior, func(t *testing.T) { provePassageChildCitation(t, prior) })
	}
}

func provePassageChildCitation(t *testing.T, prior string) {
	const home = "mh-11111111111111111111111111111111"
	const exec = "mh-22222222222222222222222222222222"
	const action = "00000000-0000-4000-8000-000000000001"
	const aside = "00000000-0000-4000-8000-000000000002"
	server := tmux.ServerIdentity{Epoch: "v1-00000000000000000000000000000000", PID: "1", StartTime: "1"}
	parent := api.SessionRef{Machine: home, TmuxID: "$0", IdentityToken: server.SessionToken("$0")}
	childSession := api.SessionRef{Machine: exec, TmuxID: "$1", IdentityToken: server.SessionToken("$1")}
	homeID, _ := machine.Parse(home)
	execID, _ := machine.Parse(exec)
	homeDir, execDir := t.TempDir(), t.TempDir()
	source := New(Config{Machine: homeID, StateDir: homeDir})
	destination := New(Config{Machine: execID, StateDir: execDir})
	request := func(g *Gateway, method, path string, body any, out any) {
		t.Helper()
		var b []byte
		if body != nil {
			b, _ = api.EncodeJSON(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(api.PassageProtocolHeader, api.PassageProtocol)
		w := httptest.NewRecorder()
		g.routes.ServeHTTP(&trackedResponseWriter{ResponseWriter: w, dispatch: "not_sent"}, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}

	origin := api.ReviewTarget{Session: parent, PaneID: "%0", Foreground: api.PeerForeground{Provider: "Codex", PID: 1, StartIdentity: "1"},
		Thread: "source-thread", Account: "source-account", Profile: "codex"}
	item := api.ReviewSource{Kind: "item", Provider: "codex", Account: origin.Account, Thread: origin.Thread,
		Turn: "source-turn", Item: "reply-item", ItemKind: "agentMessage", Cutoff: "source-turn", Projection: 1}
	words := "exact quote"
	citation := api.ReviewCitation{ID: "00000000-0000-4000-8000-000000000003", Route: parent,
		Text: words, Parts: []api.ReviewAnchor{{Source: item, StartByte: 0, EndByte: len(words), PrefixDigest: fmt.Sprintf("%x", sha256.Sum256([]byte(words)))}}}
	q := "which reply did you mean? [1] is literal."
	setup := api.ReviewAsideSetup{Machine: exec, Profile: "claude", Provider: "Claude", Account: "child-account", CWD: homeDir, Supervisor: parent}
	manifest, err := source.reviews.PrepareContext(t.Context(), action, api.ReviewContextPrepare{
		Source: parent, Destination: setup, Question: []api.ReviewSegment{{Citation: &citation}, {Text: &q}},
		Range: &api.ReviewContextRange{Target: origin, Candidates: []api.ReviewSource{item}},
	}, func(w io.Writer) (api.ReviewContextBounds, error) {
		_, err := io.WriteString(w, strings.Repeat("> old history [1]\n", 5000))
		return api.ReviewContextBounds{First: item, Last: item}, err
	})
	if err != nil {
		t.Fatal(err)
	}
	type page struct {
		Page             string `json:"page"`
		CitationManifest *struct {
			Citations []api.ReviewCitation `json:"citations"`
			Markers   []int                `json:"markers"`
		} `json:"citationManifest"`
	}
	var first page
	request(source, http.MethodGet, "/v1/review-context/"+action, nil, &first)
	if first.CitationManifest == nil || len(first.CitationManifest.Markers) != 1 || len(first.CitationManifest.Citations) != 1 {
		t.Fatalf("the prepared question omitted its one citation binding: %+v", first.CitationManifest)
	}
	offset := first.CitationManifest.Markers[0]
	if offset <= api.JobPageSize {
		t.Fatalf("marker %d does not include the history", offset)
	}
	pageOffset := offset / api.JobPageSize * api.JobPageSize
	var markerPage page
	request(source, http.MethodGet, fmt.Sprintf("/v1/review-context/%s?offset=%d", action, pageOffset), nil, &markerPage)
	raw, err := base64.StdEncoding.DecodeString(markerPage.Page)
	if err != nil || !strings.HasPrefix(string(raw[offset-pageOffset:]), "[1]\n> "+words) {
		t.Fatalf("marker does not point into the exact submitted question: %d (%v)", offset, err)
	}

	turnPath := "/v1/reviews/" + parent.Handle() + "/asides/" + aside + "/turns/" + action
	var turn api.ReviewAsideTurn
	request(source, http.MethodPut, turnPath, map[string]any{"context": manifest, "mode": "direct", "citationManifest": first.CitationManifest}, &turn)
	// The same observable PID with a different start identifies a departed actor.
	target := api.ReviewTarget{Session: childSession, PaneID: "%1", Foreground: api.PeerForeground{Provider: "Claude", PID: int64(os.Getpid()), StartIdentity: "1"},
		Thread: "child-thread", Account: setup.Account, Profile: setup.Profile}
	launch := api.ReviewAsideChild{ContextAction: action, Destination: &setup, EffectiveModel: "sonnet", Supervisor: &parent, Ready: &target,
		AsideID: aside, Digest: turn.LaunchDigest, State: "created",
		Child: &api.Target{TmuxID: childSession.TmuxID, IdentityToken: childSession.IdentityToken, PaneID: target.PaneID}}
	request(source, http.MethodPut, turnPath+"/binding", api.ReviewAsideBinding{Launch: launch, Target: &target}, &turn)
	accepted, owned, err := destination.reviews.ClaimInput(action, *turn.Input)
	if err != nil || !owned {
		t.Fatalf("first custody %v %v", owned, err)
	}
	socket := filepath.Join(execDir, "j", "child-fixture")
	if err := destination.reviews.BindWorker(action, socket); err != nil {
		t.Fatal(err)
	}
	pending := accepted
	if prior == "unbound" {
		pending.State, pending.ActualRoot = "accepted", action
	} else {
		pending.State = prior
		request(source, http.MethodPut, turnPath+"/receipt", pending, &turn)
	}
	if _, err := destination.reviews.FinishInput(pending); err != nil {
		t.Fatal(err)
	}
	accepted.State, accepted.ActualRoot = "accepted", action
	accepted.AcceptedItem = "child-1"
	workerDoc, err := api.EncodeJSON(map[string]any{"entries": map[string]any{
		action: map[string]any{"thread": target.Thread, "state": accepted.State,
			"actual_root": accepted.ActualRoot, "accepted_item": accepted.AcceptedItem},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(managedworker.ResultDirectory(execDir), 0700); err != nil {
		t.Fatal(err)
	}
	if err := privatefile.WriteFile(filepath.Join(managedworker.ResultDirectory(execDir), "managed-"+filepath.Base(socket)+".json"), workerDoc); err != nil {
		t.Fatal(err)
	}
	query := api.ReviewBindingQuery{Provider: "claude", Account: target.Account, Thread: target.Thread,
		Items: []api.ReviewBindingItem{{Turn: action, Item: "child-1"}, {Turn: action, Item: "identical-child-2"}}}
	type answer struct {
		Bindings []api.ReviewBinding `json:"bindings"`
		Asides   []struct {
			Home    api.SessionRef    `json:"home"`
			AsideID string            `json:"asideId"`
			Receipt api.ReviewReceipt `json:"receipt"`
		} `json:"asides"`
	}
	// The accepting host never stores the text of the citation.
	destination = New(Config{Machine: execID, StateDir: execDir})
	if prior == "unbound" {
		var remote answer
		request(destination, http.MethodPost, "/v1/review-bindings", query, &remote)
		if len(remote.Bindings) != 0 || len(remote.Asides) != 1 || remote.Asides[0].Home != parent ||
			remote.Asides[0].AsideID != aside || remote.Asides[0].Receipt != accepted {
			t.Fatalf("wrong exact execution route: %+v", remote)
		}
	}
	// A fresh real client recovers the home receipt without an input call.
	source = New(Config{Machine: homeID, StateDir: homeDir})
	var execReads atomic.Int32
	serverFor := func(g *Gateway) *httptest.Server {
		mux := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/v1/review-input/") {
				if g != destination || r.Method != http.MethodGet || r.URL.Path != "/v1/review-input/"+action || prior == "unbound" {
					t.Error("receipt lookup reached provider-input authority")
					w.WriteHeader(http.StatusConflict)
					return
				}
				execReads.Add(1)
			}
			g.routes.ServeHTTP(&trackedResponseWriter{ResponseWriter: w, dispatch: "not_sent"}, r)
		}))
		t.Cleanup(mux.Close)
		return mux
	}
	homeServer, execServer := serverFor(source), serverFor(destination)
	client := fleetclient.New(t.TempDir(), fleet.Local{
		Machine: "mh-33333333333333333333333333333333",
		Machines: []fleet.Machine{
			{Machine: home, Origin: homeServer.URL}, {Machine: exec, Origin: execServer.URL},
		},
	})
	if prior != "unbound" {
		request(source, http.MethodGet, turnPath, nil, &turn)
		if turn.Receipt == nil || *turn.Receipt != pending {
			t.Fatalf("home lost its original %s receipt: %+v", prior, turn.Receipt)
		}
		resolved, err := client.ResumeAside(t.Context(), home, parent.Handle(), aside, action, manifest.SHA256)
		if err != nil || resolved.Receipt == nil || *resolved.Receipt != accepted || execReads.Load() != 1 {
			t.Fatalf("expected exact accepted item after one execution read, got %+v with %d reads (%v)", resolved.Receipt, execReads.Load(), err)
		}
		request(source, http.MethodGet, turnPath, nil, &turn)
		if turn.Receipt == nil || *turn.Receipt != accepted {
			t.Fatalf("home did not keep the accepted action/root/item: %+v", turn.Receipt)
		}
	}
	bindings, err := client.ReviewBindings(t.Context(), exec, query)
	if err != nil || len(bindings) != 1 || bindings[0].Item != accepted.AcceptedItem ||
		bindings[0].ActionID != action || len(bindings[0].Markers) != 1 ||
		bindings[0].Markers[0] != offset || bindings[0].Citations[0].ID != citation.ID {
		t.Fatalf("wrong binding after client reconciled the late home receipt: %+v (%v)", bindings, err)
	}
}
