package sessionui

import (
	"slices"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/fleetclient"
)

func TestExternalSessionKeyGuards(t *testing.T) {
	row := fleetclient.Row{Available: true, Label: "host", Session: fleetclient.Session{
		Name: "atlas", NameMode: "manual", Ref: fleetclient.Ref{Reference: fleetclient.Reference{TmuxID: "$1"}},
	}}
	m := &model{client: &fleetclient.Client{}, rows: []browserRow{sessionBrowserRow(&row)}}
	for _, kind := range []string{"external", "unsupported"} {
		row.Session.Open.Kind = kind
		keys := m.keys()
		for _, press := range []string{"r", "g", "p", "s", "x"} {
			i := slices.IndexFunc(keys, func(k key) bool { return slices.Contains(k.keys, press) })
			if i < 0 {
				t.Fatalf("missing %s key for %s", press, kind)
			}
			refused := keys[i].refusal(m) != ""
			if refused != (kind == "unsupported" || press == "s" || press == "x") {
				t.Errorf("%s %s refused = %t", kind, press, refused)
			}
		}
	}
}

func TestMetadataQuestionsFollowSessionAcrossPaneSelection(t *testing.T) {
	ref := fleetclient.Reference{Machine: "host", TmuxID: "$1", IdentityToken: "first", PaneID: "%2"}
	row := fleetclient.Row{Available: true, Label: "host", Session: fleetclient.Session{
		Name: "atlas", NameMode: "manual", Ref: fleetclient.Ref{Reference: ref},
	}}
	m := &model{}
	for _, q := range []*question{m.newRename(row), m.newGroup(row)} {
		q.slot.input = newBarField("field")
		current := row
		current.Session.Ref.PaneID = "%3"
		m.tree = map[api.SessionRef]*treeNode{ref.SessionRef(): {row: current}}
		if f := q.check(m); f.ended != nil || f.why != "" {
			t.Errorf("%s refused a pane change: %+v", q.verb, f)
		}
		current.Session.Ref.IdentityToken = "second"
		m.tree = map[api.SessionRef]*treeNode{current.Session.Ref.SessionRef(): {row: current}}
		if f := q.check(m); f.ended == nil {
			t.Errorf("%s followed a replacement session", q.verb)
		}
	}
}

func TestSelectedParentRefusesReplacementWriter(t *testing.T) {
	m, row, target := closeFixture(t, "host")
	row.Session.Slot = &api.RecoverySlotRef{SessionID: api.RecoverySessionID(api.NewUUID()), Revision: 1}
	endpoint, err := m.exactParentRow(&row)
	if err != nil {
		t.Fatal(err)
	}
	m.tree = map[api.SessionRef]*treeNode{row.Session.Ref.SessionRef(): {row: row}}
	s := slot{selected: m.boundParentOption(&endpoint)}
	option, _ := m.parentOption(row)
	if s.index([]barOption{option}) < 0 {
		t.Fatal("bound parent does not match its live option")
	}
	binding := target.Binding.(api.ManagedBinding)
	binding.Epoch = api.NewUUID()
	target.Binding = binding
	row.Session.LiveTargets = []api.LiveTarget{target}
	option, _ = m.parentOption(row)
	if s.index([]barOption{option}) >= 0 {
		t.Fatal("retained parent matched a new writer for the same conversation")
	}
}
