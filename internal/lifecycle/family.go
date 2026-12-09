package lifecycle

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"sync"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

var (
	ErrFamilyChanged    = errors.New("session or family changed")
	ErrCloseConflict    = errors.New("close operation conflicts with an existing receipt")
	ErrFamilyPending    = errors.New("family has an unsettled admission or close")
	ErrCloseUnavailable = errors.New("close participant unavailable")
)

type CloseRuntime interface {
	CloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string, api.CloseAuthority) api.CloseEffect
}

// These reads authenticate the specific owner directly. A coordinator's
// forwarded claim that a different participant prepared or closed is insufficient.
type ClosePeers interface {
	Family(context.Context, api.SessionAddress) (api.CloseMember, error)
	Decision(context.Context, api.CloseAttempt) (api.CloseDecision, error)
	ParticipantStatus(context.Context, api.LiveAddress, api.CloseParticipant) (api.MemberReceipt, error)
	BirthStatus(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
}

type CloseService struct {
	executing        sync.Map // exact instance -> authorized operation in this process
	Store            *Store
	Host, Enrollment string
	Peers            ClosePeers
	Runtime          CloseRuntime
}

func (s *CloseService) local(a api.LiveAddress) bool {
	return a.Host == s.Host && a.Enrollment == s.Enrollment
}

func closeTx(ctx context.Context, db *sql.DB, run func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := run(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func closeDigest(b []byte) string { v := sha256.Sum256(b); return hex.EncodeToString(v[:]) }

func validCloseMode(t api.LiveTarget, mode string) bool {
	return mode == closeMode(t) || mode == "interrupt" && closeMode(t) == "terminal"
}

func closeMode(t api.LiveTarget) string {
	switch t.Binding.(type) {
	case api.ManagedBinding:
		return "managed"
	default:
		return "terminal"
	}
}

// The store owns membership. Freeze it with the exact execution, without
// resolving peers inside a database transaction.
func (s *CloseService) family(ctx context.Context, tx *sql.Tx, t api.LiveTarget) (api.CloseMember, error) {
	family, err := s.Store.familyMembership(ctx, tx, t)
	if err != nil {
		return api.CloseMember{}, err
	}
	m := api.CloseMember{Target: t, Incarnation: family.Endpoint.Incarnation, Mode: closeMode(t), Revision: family.FamilyRevision, Children: []api.LiveTarget{},
		Membership: &api.CloseMembership{
			Session: api.SessionAddress{Host: t.Address.Host, Enrollment: t.Address.Enrollment, SessionID: family.Endpoint.SessionID},
			Parent:  family.Parent, ParentRevision: family.Revision, Children: family.Children,
		}}
	err = tx.QueryRowContext(ctx, "SELECT name FROM instance WHERE id=?", t.Address.Instance).Scan(&m.Name)
	return m, err
}

func (s *CloseService) Family(ctx context.Context, slot api.SessionAddress) (m api.CloseMember, err error) {
	err = closeTx(ctx, s.Store.db, func(tx *sql.Tx) error {
		if err := s.Store.checkGate(ctx, tx, s.Store.Incarnation()); err != nil {
			return err
		}
		endpoint, err := s.Store.resolveFamilySession(ctx, tx, slot)
		if err != nil {
			return err
		}
		m, err = s.family(ctx, tx, endpoint.Target)
		return err
	})
	return
}

func (s *CloseService) preview(ctx context.Context, key api.OperationKey, root api.CloseMember, runAs api.CloseAuthority) (api.ClosePlan, error) {
	plan := api.ClosePlan{ID: key.ID, Members: []api.CloseMember{root}, RunAs: runAs}
	if root.Membership == nil {
		return plan, ErrFamilyChanged
	}
	seen := map[api.SessionAddress]bool{root.Membership.Session: true}
	for i := 0; i < len(plan.Members); i++ {
		parent := plan.Members[i].Membership
		for _, child := range parent.Children {
			if !child.Session.Valid() || child.Revision == "" || seen[child.Session] {
				return plan, ErrFamilyChanged
			}
			seen[child.Session] = true
			var node api.CloseMember
			var err error
			if child.Session.Host == s.Host && child.Session.Enrollment == s.Enrollment {
				node, err = s.Family(ctx, child.Session)
			} else if s.Peers != nil {
				node, err = s.Peers.Family(ctx, child.Session)
			} else {
				return plan, ErrCloseUnavailable
			}
			if err != nil {
				return plan, err
			}
			want := api.FamilyLink{Session: parent.Session, Revision: child.Revision}
			if node.Membership == nil || node.Membership.Session != child.Session || node.Membership.Parent == nil || *node.Membership.Parent != want ||
				!node.Target.Valid() || node.Target.Address.Host != child.Session.Host || node.Target.Address.Enrollment != child.Session.Enrollment ||
				node.Mode != closeMode(node.Target) || !api.ValidUUID(string(node.Incarnation)) || node.Revision < 0 || len(node.Children) != 0 {
				return plan, ErrFamilyChanged
			}
			if root.Mode != "terminal" && node.Mode == "terminal" {
				node.Mode = "interrupt"
			}
			plan.Members[i].Children = append(plan.Members[i].Children, node.Target)
			plan.Members = append(plan.Members, node)
		}
	}
	b, err := api.EncodeJSON(plan)
	if err != nil {
		return plan, err
	}
	plan.Digest = closeDigest(b)
	return plan, nil
}

// A successor does not inherit authority to change an unsettled historical
// family. The slot association keeps that check local to this family.
const earlierFamilyCustody = `EXISTS(SELECT 1 FROM recovery_session r JOIN recovery_family_custody f ON f.slot=r.id
 WHERE r.instance=? AND f.instance!=r.instance)`

func checkEarlierFamily(ctx context.Context, tx *sql.Tx, id api.InstanceID) error {
	var unsettled bool
	err := tx.QueryRowContext(ctx, "SELECT "+earlierFamilyCustody, id).Scan(&unsettled)
	if err == nil && unsettled {
		return ErrFamilyPending
	}
	return err
}

func checkUnfenced(ctx context.Context, tx *sql.Tx, id api.InstanceID) error {
	var fenced bool
	err := tx.QueryRowContext(ctx, `WITH members(id) AS (
	SELECT ? UNION SELECT i.id FROM instance i JOIN instance subject ON subject.id=? AND i.recovery_slot=subject.recovery_slot)
	SELECT EXISTS(SELECT 1 FROM participant WHERE instance IN members AND phase IN ('prepared','dispatching','unresolved'))
	    OR EXISTS(SELECT 1 FROM parent_participant WHERE instance IN members AND phase IN ('prepared','applied'))`, id, id).Scan(&fenced)
	if err == nil && fenced {
		return ErrFamilyPending
	}
	return err
}
