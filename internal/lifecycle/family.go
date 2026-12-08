package lifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
	"golang.org/x/sync/singleflight"
)

var (
	ErrFamilyChanged    = errors.New("session or family changed")
	ErrCloseConflict    = errors.New("close operation conflicts with an existing receipt")
	ErrFamilyPending    = errors.New("family has an unsettled admission or close")
	ErrCloseUnavailable = errors.New("close participant unavailable")
)

type CloseRuntime interface {
	CloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string, api.CloseAuthority) api.CloseEffect
	ObserveCloseTarget(context.Context, api.OperationKey, api.LiveTarget, string, string) (api.CloseEffect, bool)
}

// These reads authenticate the specific owner directly. A coordinator's
// forwarded claim that a different participant prepared or closed is insufficient.
type ClosePeers interface {
	Family(context.Context, api.LiveTarget) (api.CloseMember, error)
	Decision(context.Context, api.CloseAttempt) (api.CloseDecision, error)
	ParticipantStatus(context.Context, api.LiveAddress, api.CloseParticipant) (api.MemberReceipt, error)
	PutCloseParticipant(context.Context, api.LiveAddress, api.CloseParticipant, string) (api.MemberReceipt, error)
	BirthStatus(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
	FinishChild(context.Context, api.ChildAdmission) (api.ChildDisposition, error)
}

type CloseService struct {
	host      context.Context    // owns confirmed work after the submitting client leaves
	families  singleflight.Group // foreground confirmation and recovery drive the same attempt
	executing sync.Map           // exact instance -> authorized operation in this process
	store     *Store
	peers     ClosePeers
	runtime   CloseRuntime
}

func NewCloseService(host context.Context, store *Store, runtime CloseRuntime, peers ClosePeers) *CloseService {
	return &CloseService{host: host, store: store, runtime: runtime, peers: peers}
}

func (s *CloseService) local(a api.LiveAddress) bool {
	return a.Host == s.store.host && a.Enrollment == s.store.enrollment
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

// Read one instance and its indexed edges in the same snapshot. Pending
// admissions block both preview and prepare. No runtime or catalog reads.
func (s *CloseService) family(ctx context.Context, tx *sql.Tx, t api.LiveTarget) (api.CloseMember, error) {
	if !s.local(t.Address) || !t.Valid() {
		return api.CloseMember{}, ErrFamilyChanged
	}
	var moving bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM parent_participant WHERE instance=? AND phase IN ('prepared','applied'))", t.Address.Instance).Scan(&moving); err != nil {
		return api.CloseMember{}, err
	}
	if moving {
		return api.CloseMember{}, ErrFamilyPending
	}
	m := api.CloseMember{Target: t, Incarnation: s.store.Incarnation(), Mode: closeMode(t), Children: []api.LiveTarget{}}
	var binding []byte
	var phase string
	if err := tx.QueryRowContext(ctx, "SELECT binding,phase,family_revision,name FROM instance WHERE id=?", t.Address.Instance).Scan(&binding, &phase, &m.Revision, &m.Name); err != nil {
		return m, err
	}
	expected, err := api.EncodeSessionBinding(t.Binding)
	if err != nil {
		return m, err
	}
	if phase != "active" || !bytes.Equal(binding, expected) {
		return m, ErrFamilyChanged
	}
	rows, err := tx.QueryContext(ctx, "SELECT state,child FROM edge WHERE parent=? AND state IN ('reserved','linked') ORDER BY admission", t.Address.Instance)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	for rows.Next() {
		var st string
		var child []byte
		if err := rows.Scan(&st, &child); err != nil {
			return m, err
		}
		if st == "reserved" {
			return m, ErrFamilyPending
		}
		var live api.LiveTarget
		if err := json.Unmarshal(child, &live); err != nil {
			return m, err
		}
		m.Children = append(m.Children, live)
	}
	return m, rows.Err()
}

func (s *CloseService) Family(ctx context.Context, t api.LiveTarget) (m api.CloseMember, err error) {
	err = closeTx(ctx, s.store.db, func(tx *sql.Tx) error { var e error; m, e = s.family(ctx, tx, t); return e })
	return
}

func (s *CloseService) preview(ctx context.Context, key api.OperationKey, root api.CloseMember, runAs api.CloseAuthority) (api.ClosePlan, error) {
	plan := api.ClosePlan{ID: key.ID, Members: []api.CloseMember{root}, RunAs: runAs}
	seen := map[api.LiveAddress]bool{root.Target.Address: true}
	for i := 0; i < len(plan.Members); i++ {
		for _, child := range plan.Members[i].Children {
			if seen[child.Address] {
				return plan, ErrFamilyChanged
			}
			seen[child.Address] = true
			var node api.CloseMember
			var err error
			if s.local(child.Address) {
				node, err = s.Family(ctx, child)
			} else if s.peers != nil {
				node, err = s.peers.Family(ctx, child)
			} else {
				return plan, ErrCloseUnavailable
			}
			if err != nil {
				return plan, err
			}
			if node.Target != child || node.Mode != closeMode(child) || node.Incarnation == "" || node.Revision < 0 {
				return plan, ErrFamilyChanged
			}
			if root.Mode != "terminal" && node.Mode == "terminal" {
				node.Mode = "interrupt"
			}
			plan.Members = append(plan.Members, node)
		}
	}
	var err error
	plan.Digest, err = plan.ScopeDigest()
	return plan, err
}

func checkUnfenced(ctx context.Context, tx *sql.Tx, id api.InstanceID) error {
	var fenced bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM participant WHERE instance=? AND phase IN ('prepared','dispatching','unresolved')) OR EXISTS(SELECT 1 FROM parent_participant WHERE instance=? AND phase IN ('prepared','applied'))", id, id).Scan(&fenced)
	if err == nil && fenced {
		return ErrFamilyPending
	}
	return err
}
