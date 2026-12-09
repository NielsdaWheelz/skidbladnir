package lifecycle

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func (s *CloseService) confirm(ctx context.Context, tx *sql.Tx, owner string, k api.OperationKey, c api.CloseCommand) (r api.LifecycleCloseResult, preview bool, err error) {
	var data []byte
	var proposer, proposalKind string
	err = tx.QueryRowContext(ctx, `SELECT p.plan,o.owner,json_extract(CAST(o.request AS TEXT),'$.kind')
		FROM close_plan p JOIN operation o ON o.incarnation=p.incarnation AND o.id=p.id
		WHERE p.incarnation=? AND p.id=? AND o.kind='close' AND o.phase='needs_confirmation' AND o.executor=?`,
		k.Incarnation, c.Plan, hostCloseExecutor).Scan(&data, &proposer, &proposalKind)
	if err != nil {
		return r, false, err
	}
	if proposer != owner {
		return r, false, ErrLaunchOwner
	}
	var p api.ClosePlan
	if err := json.Unmarshal(data, &p); err != nil {
		return r, false, err
	}
	if len(p.Members) == 0 || p.ID != c.Plan || p.Digest != c.Digest || p.RunAs != c.RunAs {
		return r, false, ErrFamilyChanged
	}
	preview = proposalKind == "preview"
	// Legacy leaf proposals allow fresh confirmation after abort. Reviewed
	// previews are consumed once, even if preparation later rejects the scope.
	result, err := tx.ExecContext(ctx, `INSERT INTO close_attempt(plan_incarnation,plan,id,decision)
		SELECT ?,?,?,'preparing' WHERE NOT ? OR NOT EXISTS
		(SELECT 1 FROM close_attempt WHERE plan_incarnation=? AND plan=?)`,
		k.Incarnation, p.ID, k.ID, preview, k.Incarnation, p.ID)
	if isUniqueConflict(err) {
		return r, false, ErrCloseConflict
	}
	if err != nil {
		return r, false, err
	}
	if n, err := result.RowsAffected(); err != nil || n == 0 {
		return r, false, errors.Join(err, ErrCloseConflict)
	}
	a := api.CloseAttempt{Root: p.Members[0].Target.Address, Plan: api.OperationKey{ID: p.ID, Incarnation: k.Incarnation}, ID: k.ID, Digest: p.Digest}
	return api.LifecycleCloseResult{Phase: api.CloseClosing, Attempt: &a}, preview, nil
}

func (s *CloseService) Decision(ctx context.Context, a api.CloseAttempt) (api.CloseDecision, error) {
	d := api.CloseDecision{Attempt: a}
	if !s.local(a.Root) || !a.Plan.Valid() || !api.ValidUUID(a.ID) {
		return d, ErrFamilyChanged
	}
	var b []byte
	var executor sql.NullString
	err := s.store.db.QueryRowContext(ctx, `SELECT c.plan,a.decision,o.executor
		FROM close_plan c JOIN close_attempt a ON a.plan_incarnation=c.incarnation AND a.plan=c.id
		JOIN operation o ON o.incarnation=a.plan_incarnation AND o.id=a.id AND o.kind='close'
		WHERE c.incarnation=? AND c.id=? AND a.id=?`, a.Plan.Incarnation, a.Plan.ID, a.ID).Scan(&b, &d.Decision, &executor)
	if err != nil {
		return d, err
	}
	if err = json.Unmarshal(b, &d.Plan); err != nil {
		return d, err
	}
	if len(d.Plan.Members) == 0 || d.Plan.Members[0].Target.Address != a.Root || d.Plan.Digest != a.Digest {
		return d, ErrCloseConflict
	}
	if executor.String != hostCloseExecutor {
		d.Historical = true
	} else {
		d.Historical, err = s.historical(ctx, a.Plan.Incarnation)
	}
	return d, err
}

func who(a api.CloseAttempt, m api.CloseMember) api.CloseParticipant {
	return api.CloseParticipant{Attempt: a, Instance: m.Target.Address.Instance, Incarnation: m.Incarnation}
}

func (s *CloseService) memberStatus(ctx context.Context, a api.CloseAttempt, m api.CloseMember) (api.MemberReceipt, error) {
	q := who(a, m)
	var r api.MemberReceipt
	var err error
	if s.local(m.Target.Address) {
		r, err = s.ParticipantStatus(ctx, q)
	} else if s.peers != nil {
		r, err = s.peers.ParticipantStatus(ctx, m.Target.Address, q)
	} else {
		err = ErrCloseUnavailable
	}
	if err == nil && (r.Participant != q || r.Historical) {
		return r, ErrCloseConflict
	}
	return r, err
}

// The root has already obtained each durable prepare from its owner. A
// participant cannot release it without the root's durable abort.
func (s *CloseService) decide(ctx context.Context, d api.CloseDecision, choice string) error {
	a := d.Attempt
	return closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		if err := s.store.checkMutation(ctx, tx, a.Plan.Incarnation); err != nil {
			return err
		}
		if choice == "commit" {
			for _, m := range d.Plan.Members {
				if err := checkRestoredPeer(ctx, tx, m.Target.Address.Enrollment, m.Incarnation); err != nil {
					return err
				}
			}
		}
		res, err := tx.ExecContext(ctx, "UPDATE close_attempt SET decision=? WHERE plan_incarnation=? AND plan=? AND id=? AND decision='preparing'", choice, a.Plan.Incarnation, a.Plan.ID, a.ID)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrCloseConflict
		}
		if choice == "abort" {
			return updateClose(ctx, tx, api.OperationKey{Incarnation: a.Plan.Incarnation, ID: a.ID}, api.LifecycleCloseResult{Phase: "refused", Reason: "plan_aborted", Attempt: &a})
		}
		return nil
	})
}

func (s *CloseService) verifiedPlan(ctx context.Context, q api.CloseParticipant) (d api.CloseDecision, m api.CloseMember, err error) {
	if !q.Attempt.Root.Valid() || !q.Attempt.Plan.Valid() || !api.ValidUUID(q.Attempt.ID) || !api.ValidUUID(string(q.Instance)) || q.Incarnation != s.store.Incarnation() {
		err = ErrFamilyChanged
		return
	}
	if s.local(q.Attempt.Root) {
		d, err = s.Decision(ctx, q.Attempt)
	} else if s.peers != nil {
		d, err = s.peers.Decision(ctx, q.Attempt)
	} else {
		err = ErrCloseUnavailable
	}
	if err != nil {
		return
	}
	if d.Historical {
		return d, m, ErrIncarnation
	}
	digest, err := d.Plan.ScopeDigest()
	if err != nil {
		return d, m, err
	}
	if digest != q.Attempt.Digest {
		return d, m, ErrCloseConflict
	}
	if d.Attempt != q.Attempt || d.Plan.ID != q.Attempt.Plan.ID || d.Plan.Digest != q.Attempt.Digest || len(d.Plan.Members) == 0 || d.Plan.Members[0].Target.Address != q.Attempt.Root {
		err = ErrFamilyChanged
		return
	}
	for _, candidate := range d.Plan.Members {
		if who(q.Attempt, candidate) == q && s.local(candidate.Target.Address) {
			m = candidate
			return
		}
	}
	err = ErrFamilyChanged
	return
}

const participantQuery = "SELECT receipt FROM participant WHERE root=? AND plan_incarnation=? AND plan=? AND attempt=? AND instance=?"

func memberKey(q api.CloseParticipant) []any {
	return []any{q.Attempt.Root.Host, q.Attempt.Plan.Incarnation, q.Attempt.Plan.ID, q.Attempt.ID, q.Instance}
}
func readMember(row *sql.Row, q api.CloseParticipant) (r api.MemberReceipt, err error) {
	var b []byte
	if err = row.Scan(&b); err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err == nil && r.Participant != q {
		err = ErrCloseConflict
	}
	return
}
func (s *CloseService) ParticipantStatus(ctx context.Context, q api.CloseParticipant) (api.MemberReceipt, error) {
	r, err := readMember(s.store.db.QueryRowContext(ctx, participantQuery, memberKey(q)...), q)
	if err == nil {
		r.Historical, err = s.historical(ctx, q.Incarnation)
	}
	if err == nil && !r.Historical && r.ParentCleanup == "pending" {
		r.ParentCleanup, err = s.parentCleanup(ctx, q.Instance)
	}
	if err != nil || r.Historical || r.Phase != "dispatching" && r.Phase != "unresolved" || q.Incarnation != s.store.Incarnation() {
		return r, err
	}
	_, m, err := s.verifiedPlan(ctx, q)
	if err != nil {
		return r, nil
	}
	effect, provider, ok := s.observeEffect(ctx, api.OperationKey{ID: q.Attempt.ID, Incarnation: q.Incarnation}, m.Target, m.Mode)
	if !ok {
		return r, nil
	}
	return s.finishMember(ctx, q, m.Target, provider, effect, r)
}

func (s *CloseService) finishMember(ctx context.Context, q api.CloseParticipant, target api.LiveTarget, provider string, effect api.CloseEffect, r api.MemberReceipt) (api.MemberReceipt, error) {
	err := closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, q.Attempt.Root.Enrollment, q.Attempt.Plan.Incarnation); err != nil {
			return err
		}
		if err := s.store.checkMutation(ctx, tx, q.Incarnation); err != nil {
			return err
		}
		current, err := readMember(tx.QueryRowContext(ctx, participantQuery, memberKey(q)...), q)
		if err != nil {
			return err
		}
		if current.Phase == "closed" || current.Phase == "refused" ||
			current.Phase == api.MemberDispatching && effect.Phase == api.EffectPending {
			r = current
			return nil
		}
		advance, err := newCloseEvidence(ctx, tx, target, current.Effect, effect)
		if err != nil || !advance {
			r = current
			return err
		}
		result, err := finishEffect(ctx, tx, target, provider, effect)
		if err != nil {
			return err
		}
		r.Phase, r.Effect, r.ParentCleanup = api.CloseMemberPhase(result.Phase), result.Effect, result.ParentCleanup
		if result.Phase == api.CloseClosing {
			r.Phase = api.MemberDispatching
		}
		r.Participant = q
		return saveMember(ctx, tx, r)
	})
	if errors.Is(err, ErrGated) {
		return r, nil
	}
	if err == nil {
		s.store.publishCurrent(ctx)
	}
	return r, err
}

func saveMember(ctx context.Context, tx *sql.Tx, r api.MemberReceipt) error {
	b, err := api.EncodeJSON(r)
	if err != nil {
		return err
	}
	args := append(memberKey(r.Participant), r.Participant.Attempt.Digest, r.Phase, b)
	_, err = tx.ExecContext(ctx, `INSERT INTO participant(root,plan_incarnation,plan,attempt,instance,digest,phase,receipt) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(root,plan_incarnation,plan,attempt,instance) DO UPDATE SET phase=excluded.phase,receipt=excluded.receipt`, args...)
	if err != nil || r.Phase != "dispatching" && r.Phase != "refused" {
		return err
	}
	who := r.Participant
	slot, err := scanRecoverySession(tx.QueryRowContext(ctx, selectRecoverySession+" WHERE instance=?", who.Instance))
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if slot.Close == who.Attempt.Plan && slot.MemberRoot == who.Attempt.Root.Host && slot.MemberAttempt == who.Attempt.ID {
		if r.Phase == "refused" {
			return restoreRefusedRecoveryMember(ctx, tx, slot.RecoverySlotRef, who)
		}
		return nil
	}
	if r.Phase == "dispatching" {
		return closeRecoveryMember(ctx, tx, slot.RecoverySlotRef, who)
	}
	return nil
}

func containsChild(m api.CloseMember, t api.LiveTarget) bool {
	for _, c := range m.Children {
		if c == t {
			return true
		}
	}
	return false
}

// Parents prepare before their children. After commit, dispatch goes the other
// way and requires a positive receipt from every direct child.
func (s *CloseService) allowMember(ctx context.Context, action string, d api.CloseDecision, m api.CloseMember) error {
	switch action {
	case "abort":
		if d.Decision != "abort" {
			return ErrCloseConflict
		}
	case "prepare":
		if d.Decision != "preparing" {
			return ErrCloseConflict
		}
	case "execute":
		if d.Decision != "commit" {
			return ErrFamilyPending
		}
	default:
		return ErrFamilyChanged
	}
	if action == "abort" {
		return nil
	}
	for _, other := range d.Plan.Members {
		var needed api.CloseMemberPhase
		if action == "prepare" && containsChild(other, m.Target) {
			needed = "prepared"
		}
		if action == "execute" && containsChild(m, other.Target) {
			needed = "closed"
		}
		if needed == "" {
			continue
		}
		r, err := s.memberStatus(ctx, d.Attempt, other)
		if err != nil {
			return err
		}
		if needed == "closed" && r.Phase == "refused" {
			return errChildRefused
		}
		if r.Phase != needed {
			return ErrFamilyPending
		}
	}
	return nil
}

func (s *CloseService) Participant(ctx context.Context, q api.CloseParticipant, action string) (r api.MemberReceipt, err error) {
	defer func() {
		// A known rejection of prepare proves no dispatch. Transport failures
		// are not reclassified as rejection.
		if action == "prepare" && (errors.Is(err, ErrFamilyChanged) || errors.Is(err, ErrCloseConflict) || errors.Is(err, ErrIncarnation)) {
			r = api.MemberReceipt{Participant: q, Phase: "refused", Effect: &api.CloseEffect{Phase: "refused", Reason: "family_changed", Terminal: "not_sent"}}
			err = nil
		}
	}()
	d, m, err := s.verifiedPlan(ctx, q)
	if err != nil {
		return r, err
	}
	// A duplicate reads only its own committed disposition after the root check.
	prior, err := s.ParticipantStatus(ctx, q)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	if err == nil && (action == "prepare" && prior.Phase == "prepared" || action == "abort" && prior.Phase == "aborted" || action == "execute" && prior.Phase != "prepared") {
		return prior, nil
	}
	admission := s.allowMember(ctx, action, d, m)
	if admission != nil && !errors.Is(admission, errChildRefused) {
		return r, admission
	}
	dispatch := false
	k := api.OperationKey{Incarnation: q.Incarnation, ID: q.Attempt.ID}
	defer func() {
		if dispatch {
			s.executing.CompareAndDelete(q.Instance, k)
		}
	}()
	var provider string
	err = closeTx(ctx, s.store.db, func(tx *sql.Tx) error {
		if err := checkRestoredPeer(ctx, tx, q.Attempt.Root.Enrollment, q.Attempt.Plan.Incarnation); err != nil {
			return err
		}
		if err := s.store.checkMutation(ctx, tx, q.Incarnation); err != nil {
			return err
		}
		prior, err := readMember(tx.QueryRowContext(ctx, participantQuery, memberKey(q)...), q)
		missing := errors.Is(err, sql.ErrNoRows)
		if err != nil && !missing {
			return err
		}
		r = api.MemberReceipt{Participant: q}
		switch action {
		case "abort":
			if !missing && prior.Phase != "prepared" && prior.Phase != "aborted" {
				return ErrCloseConflict
			}
			r.Phase = "aborted"
		case "prepare":
			if !missing {
				if prior.Phase != "prepared" {
					return ErrCloseConflict
				}
				r = prior
				return nil
			}
			node, err := s.family(ctx, tx, m.Target)
			if errors.Is(err, sql.ErrNoRows) || errors.Is(err, ErrFamilyPending) {
				return ErrFamilyChanged
			}
			if err != nil {
				return err
			}
			if !validCloseMode(m.Target, m.Mode) {
				return ErrFamilyChanged
			}
			node.Mode = m.Mode
			node.Name = m.Name
			// Each child independently prepares its own exact execution. This
			// owner rechecks the logical links, not another owner's binding.
			node.Children = m.Children
			got, err := api.EncodeJSON(node)
			if err != nil {
				return err
			}
			expected, err := api.EncodeJSON(m)
			if err != nil {
				return err
			}
			if !bytes.Equal(got, expected) {
				return ErrFamilyChanged
			}
			if err := checkUnfenced(ctx, tx, q.Instance); err != nil {
				if errors.Is(err, ErrFamilyPending) {
					return ErrFamilyChanged
				}
				return err
			}
			r.Phase = "prepared"
		case "execute":
			if missing {
				return ErrFamilyPending
			}
			if prior.Phase != "prepared" {
				r = prior
				return nil
			}
			if errors.Is(admission, errChildRefused) {
				r.Phase = "refused"
				r.Effect = &api.CloseEffect{Phase: "refused", Reason: "child_refused", Terminal: "not_sent"}
				break
			}
			if s.runtime == nil {
				return ErrCloseUnavailable
			}
			provider, err = closeProvider(ctx, tx, m.Target)
			if err != nil {
				return err
			}
			r.Phase = "dispatching"
			dispatch = true
			s.executing.Store(q.Instance, k)
			if _, err := tx.ExecContext(ctx, "UPDATE instance SET phase='closing' WHERE id=?", q.Instance); err != nil {
				return err
			}
		}
		if err := saveMember(ctx, tx, r); err != nil {
			return err
		}
		// Taking the prepare fence, or releasing it before dispatch, can hide
		// or reveal an incoming link while the endpoint remains active.
		if r.Phase == "prepared" || prior.Phase == "prepared" && (r.Phase == "aborted" || r.Phase == "refused") {
			_, err := tx.ExecContext(ctx, "UPDATE meta SET view_revision=view_revision+1")
			return err
		}
		return nil
	})
	if err != nil {
		return r, err
	}
	s.store.publishCurrent(context.WithoutCancel(ctx))
	if !dispatch {
		return r, nil
	}
	effect := s.dispatchClose(ctx, k, m.Target, m.Mode, provider)
	return s.finishMember(context.WithoutCancel(ctx), q, m.Target, provider, effect, r)
}

// Historical observations may be displayed but cannot prove a live freeze or
// authorize dispatch after an offline restore or while the host is gated.
func (s *CloseService) historical(ctx context.Context, want api.StoreIncarnation) (bool, error) {
	var historical bool
	err := s.store.db.QueryRowContext(ctx, "SELECT incarnation!=? OR gated OR EXISTS(SELECT 1 FROM workspace_restore) FROM meta WHERE singleton=1", want).Scan(&historical)
	return historical, err
}

var errChildRefused = errors.New("a confirmed child refused before effect")
