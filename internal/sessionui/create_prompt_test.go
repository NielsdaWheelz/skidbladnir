package sessionui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleet"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestManagedAntigravityInitialDraftKeepsItsEnrolledDefaults(t *testing.T) {
	host := fleetclient.Machine{Label: "fixture", Handle: "mh-0123456789abcdef0123456789abcdef"}
	profile := api.Profile{Key: "agy", Label: "Antigravity", Provider: "Antigravity", Interfaces: []api.LaunchMode{api.LaunchManaged},
		AccountScope: strings.Repeat("a", 64), ManagedAccountScope: strings.Repeat("b", 64)}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("plain submission must not read defaults or profiles", r.Method, r.URL)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	client := fleetclient.New(t.TempDir(), fleet.Local{Machines: []fleet.Machine{{Name: host.Label, Machine: host.Handle, Origin: server.URL}}})
	prompt := &createPrompt{text: "hello"}
	m := model{width: 100, height: 28, cursor: -1, client: client, ctx: t.Context(), fold: fold{kind: foldDraft},
		peers: []fleetclient.Peer{{Label: host.Label, Machine: host.Handle, OK: true, Profiles: []api.Profile{profile}}},
		form:  createDraft{send: prompt, createForm: createForm{machine: host, place: folder{path: "/project"}, target: agentTarget{profile: profile.Key, mode: api.LaunchManaged, enrollment: api.EnrollmentScope(profile.AccountScope)}}}}
	m.rail.state.Stage.Width, m.rail.state.Stage.Height = 80, 24
	if scope, _ := m.retainedScope(); scope.account != profile.ManagedAccountScope {
		t.Fatalf("managed destination selected account %s", scope.account)
	}
	cmd := m.submitInitialPrompt(false)
	if cmd == nil {
		t.Fatalf("draft refused: %s", prompt.notice)
	}
	result := cmd().(draftPromptRead)
	if len(result.requests) != 1 || result.problem != "" {
		t.Fatalf("prepared draft launch = %+v", result)
	}
	r := result.requests[0]
	if r.MachineID.String() != host.Handle || r.Profile != profile.Key || r.ExpectedAccount != profile.AccountScope || r.DefaultsRevision != "" || !r.Interactive {
		t.Fatalf("draft launch lost its account, defaults or destination: %+v", r)
	}
	m.peers[0].Profiles[0].AccountScope = strings.Repeat("d", 64)
	prompt.requests = result.requests
	if cmd := m.checkNextDraftWorkspace(); cmd != nil || prompt.notice != "selected provider account changed" || prompt.text != "hello" {
		t.Fatalf("changed account failed to keep the draft: %+v", prompt)
	}
}
