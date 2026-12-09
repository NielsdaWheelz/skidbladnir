package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"slices"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

// A grant remains occupied through participant release. Historical decisions
// and per-host receipts fence a delayed message even after the slot is reused.
const reparentSchema = `
CREATE TABLE IF NOT EXISTS parent_grant(
 op TEXT PRIMARY KEY, request BLOB NOT NULL, phase TEXT NOT NULL CHECK(phase IN ('checking','preparing','aborting','committing','releasing','aborted','done')), reason TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS active_parent_grant ON parent_grant((1)) WHERE phase NOT IN ('aborted','done');
CREATE TABLE IF NOT EXISTS parent_participant(
 op TEXT NOT NULL, instance TEXT NOT NULL, grant BLOB NOT NULL, phase TEXT NOT NULL CHECK(phase IN ('prepared','applied','released','aborted')), PRIMARY KEY(op,instance)
) STRICT;
CREATE UNIQUE INDEX IF NOT EXISTS parent_participant_lock ON parent_participant(instance) WHERE phase IN ('prepared','applied');
CREATE TRIGGER IF NOT EXISTS parent_lock_insert AFTER INSERT ON parent_participant WHEN NEW.phase='prepared'
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TRIGGER IF NOT EXISTS parent_lock_release AFTER UPDATE OF phase ON parent_participant WHEN OLD.phase!=NEW.phase AND NEW.phase IN ('released','aborted')
 BEGIN UPDATE meta SET view_revision=view_revision+1; END;
CREATE TABLE IF NOT EXISTS moved_parent(
 child TEXT PRIMARY KEY REFERENCES instance(id), child_endpoint BLOB NOT NULL, parent BLOB, revision TEXT NOT NULL, cleaned INTEGER NOT NULL DEFAULT 0 CHECK(cleaned IN (0,1))
) STRICT;
`

func (s *Store) readParent(ctx context.Context, tx *sql.Tx, child api.ParentEndpoint) (api.ParentBinding, error) {
	m, err := s.familyMembership(ctx, tx, child.Target)
	if err != nil {
		return api.ParentBinding{}, err
	}
	if child.SessionID != "" && child.SessionID != m.Endpoint.SessionID {
		return api.ParentBinding{}, ErrFamilyChanged
	}
	b := api.ParentBinding{Child: m.Endpoint, Revision: m.Revision}
	if m.Parent != nil {
		if m.Parent.Session.Host != s.host {
			return b, ErrFamilyPending
		}
		parent, err := s.resolveFamilySession(ctx, tx, m.Parent.Session)
		if err != nil {
			return b, err
		}
		// Navigation also needs the outgoing owner's matching edge.
		pm, err := s.familyMembership(ctx, tx, parent.Target)
		if err != nil {
			return b, err
		}
		if !slices.Contains(pm.Children, api.FamilyLink{Session: m.Endpoint.Session(), Revision: m.Revision}) {
			return b, ErrFamilyPending
		}
		b.Parent = &parent
	}
	return b, nil
}

// Remote membership is proved by the parent's enrolled host. The child owner
// rereads its own endpoint and incoming edge after the round trip.
func (s *Store) ReadFamilyParent(ctx context.Context, target api.LiveTarget, peer func(context.Context, api.SessionAddress) (api.CloseMember, error)) (api.ParentBinding, error) {
	m, err := s.FamilyMembership(ctx, target)
	if err != nil {
		return api.ParentBinding{}, err
	}
	if m.Parent == nil {
		return api.ParentBinding{Child: m.Endpoint, Revision: m.Revision}, nil
	}
	if m.Parent.Session.Host == s.host {
		return s.ReadParent(ctx, target)
	}
	if peer == nil {
		return api.ParentBinding{}, ErrFamilyPending
	}
	want := m.Parent.Session
	p, err := peer(ctx, want)
	if err != nil {
		return api.ParentBinding{}, err
	}
	parent := api.ParentEndpoint{Target: p.Target, Incarnation: p.Incarnation, SessionID: want.SessionID}
	if !parent.Valid() || parent.Session() != want || p.Membership == nil || p.Membership.Session != want {
		return api.ParentBinding{}, ErrFamilyChanged
	}
	found := false
	for _, link := range p.Membership.Children {
		if link.Session == m.Endpoint.Session() {
			if found || link.Revision != m.Revision {
				return api.ParentBinding{}, ErrFamilyChanged
			}
			found = true
		}
	}
	if !found {
		return api.ParentBinding{}, ErrFamilyPending
	}
	after, err := s.FamilyMembership(ctx, target)
	if err != nil {
		return api.ParentBinding{}, err
	}
	if after.Endpoint != m.Endpoint || after.Parent == nil || *after.Parent != *m.Parent {
		return api.ParentBinding{}, ErrFamilyChanged
	}
	return api.ParentBinding{Child: m.Endpoint, Revision: m.Revision, Parent: &parent}, nil
}

func (s *Store) ReadParent(ctx context.Context, target api.LiveTarget) (b api.ParentBinding, err error) {
	p := api.ParentEndpoint{Target: target, Incarnation: s.incarnation}
	err = closeTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.checkGate(ctx, tx, p.Incarnation); err != nil {
			return err
		}
		var e error
		b, e = s.readParent(ctx, tx, p)
		return e
	})
	return
}

func sameParentValue(a, b any) bool {
	left, le := api.EncodeJSON(a)
	right, re := api.EncodeJSON(b)
	return le == nil && re == nil && bytes.Equal(left, right)
}
