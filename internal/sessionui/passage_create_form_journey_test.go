package sessionui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestNativeChoiceSurvivesAProfileChange(t *testing.T) {
	host := fleetclient.Machine{Handle: "mac"}
	m := &model{
		peers: []fleetclient.Peer{{Machine: host.Handle, OK: true, Profiles: []api.Profile{{Key: "personal", Managed: true}, {Key: "work", Managed: true}}}},
		form:  createDraft{machine: host, launch: launchChoice{kind: fleetclient.LaunchAgent, profile: "personal"}, agentInterface: api.InterfaceNative},
		field: formLaunch,
	}
	m.chooseForm(1)
	if m.form.launch.profile != "work" || m.form.agentInterface != api.InterfaceNative {
		t.Fatalf("changing profile lost the explicit native choice: %+v", m.form)
	}
}

func TestChildUsesSessionDestinationFields(t *testing.T) {
	a := passageChildProfile{Machine: "mac", Host: "macbook", Profile: api.Profile{Key: "work", Label: "Work"}}
	otherLocal := passageChildProfile{Machine: "mac", Host: "macbook", Profile: api.Profile{Key: "review", Label: "Review"}}
	remote := passageChildProfile{Machine: "server", Host: "server", Profile: api.Profile{Key: "work", Label: "Work"}}
	draft := &passageChildDraft{Profile: a, Model: "parent-model", CWD: "/parent-checkout"}
	p := &passageView{ctx: t.Context(), journal: filepath.Join(t.TempDir(), "draft.json"), textW: 72, height: 24,
		name: "parent", local: passageEditorState{Child: draft},
		child: &passageChild{passageChildDraft: draft, profiles: []passageChildProfile{a, otherLocal, remote}}}
	labels := strings.Join(p.childLines(), "\n")
	if !strings.Contains(labels, "machine") || !strings.Contains(labels, "launch") || !strings.Contains(labels, "directory") {
		t.Fatal("ask opened a separate destination picker")
	}
	p.child.field = childDirectory
	if handled, next := p.childKey(tea.KeyPressMsg{Code: tea.KeyEnter}); !handled || next != nil || p.child.field != childInclude {
		t.Fatal("enter did not advance the directory field")
	}
	p.child.field = childOpen
	if handled, next := p.childKey(tea.KeyPressMsg{Code: 'x', Text: "x"}); !handled || next != nil {
		t.Fatal("typing on the preview action reached the question editor")
	}
	p.child.field = childMachine
	handled, _ := p.childKey(tea.KeyPressMsg{Code: tea.KeyRight})
	if !handled || draft.Profile != remote || draft.Model != "" || draft.CWD != "" {
		t.Fatalf("machine chooser retained the old account, model, or directory: %+v", draft)
	}
	draft.Confirmed = true
	if handled, next := p.childKey(tea.KeyPressMsg{Code: tea.KeyLeft}); !handled || next != nil || draft.Profile != remote {
		t.Fatal("a confirmed question allowed its captured destination to change")
	}
}

func TestRefusedChildLaunchPreservesAnEditableQuestion(t *testing.T) {
	old := newUUID()
	question := "why did this change?"
	draft := &passageChildDraft{AsideID: old, ActionID: newUUID(), Confirmed: true,
		Segments: []api.ReviewSegment{{Text: &question}}, Manifest: &api.ReviewContextManifest{}}
	p := &passageView{journal: filepath.Join(t.TempDir(), "draft.json"), local: passageEditorState{Child: draft},
		child: &passageChild{passageChildDraft: draft, preview: true}}
	turn := &api.ReviewAsideTurn{LaunchReceipt: &api.ReviewAsideChild{State: "refused", Reason: "invalid directory"}}
	if cmd := p.handleChild(passageChildResponse{view: p, child: p.child, turn: turn, observed: true}); cmd != nil {
		t.Fatal("refused launch triggered an automatic retry")
	}
	if draft.Confirmed || p.child.preview || draft.AsideID == old || draft.Manifest != nil || *draft.Segments[0].Text != question {
		t.Fatalf("refused launch did not leave an editable question for a fresh child: %+v", draft)
	}
}
