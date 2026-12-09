package lifecycle

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"github.com/NielsdaWheelz/skidbladnir/internal/sessions"
)

func familySurveyOwner(t *testing.T, letter string) (*Store, api.PredecessorNode) {
	t.Helper()
	ctx := t.Context()
	host, enrollment := "mh-"+strings.Repeat(letter, 32), "d-"+strings.Repeat(letter, 32)
	s, err := Create(ctx, t.TempDir(), host, enrollment, api.NewUUID())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	server := "v1-" + strings.Repeat(letter, 32) + ".42.84"
	b := api.OwnedBinding{Server: server, Session: server + ".1", Pane: "%1", Generation: api.NewUUID()}
	p := api.PredecessorNode{Live: api.LiveTarget{Address: api.LiveAddress{Host: host, Enrollment: enrollment, Instance: api.InstanceID(api.NewUUID())}, Binding: b}, SessionID: api.RecoverySessionID(api.NewUUID())}
	p.Node.Target, _ = p.Live.BindingTarget()
	p.Node.Relationship.Revision = api.BaseParentRevision
	raw, err := api.EncodeSessionBinding(b)
	if err != nil {
		t.Fatal(err)
	}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT INTO instance(id,phase,binding) VALUES(?,'active',?)", p.Live.Address.Instance, raw); err != nil {
			return err
		}
		return insertRecoverySession(ctx, tx, p.SessionID, p.Live.Address.Instance, 1, strings.Repeat("1", 64), recoveryIntent{Kind: "shell", CWD: "/work", Server: server, Pane: b.Pane})
	})
	if err != nil {
		t.Fatal(err)
	}
	return s, p
}

func TestRestoreSurveySealsLogicalFamily(t *testing.T) {
	ctx := t.Context()
	s, n := familySurveyOwner(t, "a")
	if _, err := s.db.Exec("UPDATE meta SET gated=0"); err != nil {
		t.Fatal(err)
	}
	survey := func() api.RestoreSurvey {
		t.Helper()
		p, err := s.SurveyRestore(ctx, s.enrollment, api.RestoreSweep{Action: "observe"})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	before := survey()
	// All physical receipts are unchanged when a slot acquires an incoming link.
	addr := api.SessionAddress{Host: "mh-" + strings.Repeat("b", 32), Enrollment: "d-" + strings.Repeat("b", 32), SessionID: api.RecoverySessionID(api.NewUUID())}
	err := closeTx(ctx, s.db, func(tx *sql.Tx) error {
		return confirmFamilyLink(ctx, tx, n.SessionID, api.FamilyLink{Session: addr, Revision: api.NewUUID()})
	})
	if err != nil {
		t.Fatal(err)
	}
	linked := survey()
	if before.Family == linked.Family {
		t.Error("new logical backlink reused the prior family witness")
	}
	if _, err := s.db.Exec("UPDATE recovery_session SET cwd='/changed',revision=revision+1"); err != nil {
		t.Fatal(err)
	}
	if survey().Family != linked.Family {
		t.Error("ordinary observation changed the family survey")
	}
	// A released historical edge keeps its original parent's permanent slot association.
	_, err = s.db.Exec("INSERT INTO edge(parent,admission,request,state) VALUES(?,?,?,'retired')", n.Live.Address.Instance, api.NewUUID(), []byte("{}"))
	if err != nil {
		t.Fatal(err)
	}
	historical := survey()
	if _, err = s.db.Exec("UPDATE instance SET recovery_slot=NULL WHERE id=?", n.Live.Address.Instance); err != nil {
		t.Fatal(err)
	}
	if survey().Family == historical.Family {
		t.Error("loss of a receipt's original slot reused the family witness")
	}
	// Peer restore admission must compare the same facts, even after all effects settled.
	hold, err := s.SurveyRestore(ctx, addr.Enrollment, api.RestoreSweep{Action: "hold", Peer: s.incarnation, Epoch: 1, Recovery: api.StoreIncarnation(api.NewUUID()), Family: historical.Family})
	if err != nil || hold.Held || hold.Blocker != "family history differs from backup" {
		t.Fatalf("stale family witness accepted: %+v, %v", hold, err)
	}
}

func TestTwoOwnersSealFrozenFamily(t *testing.T) {
	ctx := t.Context()
	parent, p := familySurveyOwner(t, "a")
	child, c := familySurveyOwner(t, "b")
	pr, cr := p.Node.Target.SessionRef(parent.host), c.Node.Target.SessionRef(child.host)
	c.Node.Relationship = api.Relationship{Parent: &pr, Revision: "fixture-edit"}
	p.Node.Children = []api.BranchRegistration{{Child: cr, Revision: c.Node.Relationship.Revision}}
	roster := map[string]string{parent.host: parent.enrollment, child.host: child.enrollment}
	fleet := api.NewUUID()
	stage := func(s *Store, n api.PredecessorNode, local sessions.PredecessorFamilyNode) {
		t.Helper()
		bytes, err := api.EncodeJSON(local)
		if err != nil {
			t.Fatal(err)
		}
		l := sessions.PredecessorFamily{Bytes: bytes, SHA256: closeDigest(bytes), Nodes: []sessions.PredecessorFamilyNode{local}}
		err = s.StagePredecessorSnapshot(ctx, api.PredecessorSnapshot{Fleet: fleet, Capabilities: s.Capabilities(), Generation: s.generation, Ledger: l.SHA256, Roster: roster, Nodes: []api.PredecessorNode{n}}, l)
		if err != nil {
			t.Fatal(err)
		}
	}
	stage(parent, p, sessions.PredecessorFamilyNode{Owner: pr, Children: p.Node.Children})
	stage(child, c, sessions.PredecessorFamilyNode{Owner: cr, Relationship: &c.Node.Relationship})
	votes := func() map[string]api.PredecessorPublication {
		t.Helper()
		m := map[string]api.PredecessorPublication{}
		for _, s := range []*Store{parent, child} {
			p, _, err := s.PredecessorPublication(ctx)
			if err != nil {
				t.Fatal(err)
			}
			m[s.host] = p
		}
		return m
	}
	// A stale remote source claiming a different relationship cannot get a local vote.
	bad := votes()
	remote := bad[child.host]
	remote.Snapshot.Nodes[0].Node.Relationship.Revision = "wrong-revision"
	bad[child.host] = remote
	if err := parent.CompletePredecessor(ctx, bad); !errors.Is(err, ErrFamilyChanged) {
		t.Fatalf("mismatched reciprocal frozen relationship: %v", err)
	}
	if p, active, err := parent.PredecessorPublication(ctx); err != nil || active || p.Decision != "" {
		t.Fatalf("failed proof changed vote: %+v %v %v", p, active, err)
	}
	// The owner also checks that the frozen vote still matches its exact censused slot.
	if _, err := child.db.Exec("UPDATE instance SET recovery_slot=NULL WHERE id=?", c.Live.Address.Instance); err != nil {
		t.Fatal(err)
	}
	if err := child.CompletePredecessor(ctx, votes()); err == nil || errors.Is(err, ErrFamilyPending) {
		t.Fatalf("lost own slot accepted: %v", err)
	}
	if p, active, err := child.PredecessorPublication(ctx); err != nil || active || p.Decision != "" {
		t.Fatalf("wrong slot changed vote: %+v %v %v", p, active, err)
	}
	if _, err := child.db.Exec("UPDATE instance SET recovery_slot=? WHERE id=?", c.SessionID, c.Live.Address.Instance); err != nil {
		t.Fatal(err)
	}
	if err := parent.CompletePredecessor(ctx, votes()); !errors.Is(err, ErrFamilyPending) {
		t.Fatalf("unilateral publication: %v", err)
	}
	if p, active, err := parent.PredecessorPublication(ctx); err != nil || active || p.Decision == "" {
		t.Fatalf("parent vote not held: %+v %v %v", p, active, err)
	}
	for _, s := range []*Store{child, parent, parent, child} {
		if err := s.CompletePredecessor(ctx, votes()); err != nil {
			t.Fatal(err)
		}
	}
	var key string
	var remoteSlot api.RecoverySessionID
	if err := parent.db.QueryRow("SELECT admission,child_slot FROM edge WHERE parent=? AND state='linked'", p.Live.Address.Instance).Scan(&key, &remoteSlot); err != nil || remoteSlot != c.SessionID {
		t.Fatalf("parent registration: %s %s %v", key, remoteSlot, err)
	}
	var link string
	var addr api.SessionAddress
	var raw []byte
	var parentInc, childInc api.StoreIncarnation
	if err := child.db.QueryRow("SELECT p.edge_key,p.parent_incarnation,p.child_incarnation,r.family_parent FROM predecessor_parent p JOIN instance i ON p.child=i.id JOIN recovery_session r ON r.id=i.recovery_slot WHERE i.id=? AND r.family_edge=p.edge_key", c.Live.Address.Instance).Scan(&link, &parentInc, &childInc, &raw); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &addr); err != nil {
		t.Fatal(err)
	}
	want := api.SessionAddress{Host: parent.host, Enrollment: parent.enrollment, SessionID: p.SessionID}
	if link != key || addr != want || parentInc != parent.incarnation || childInc != child.incarnation {
		t.Fatalf("child adopted wrong registration: %s %+v %s %s", link, addr, parentInc, childInc)
	}
}
